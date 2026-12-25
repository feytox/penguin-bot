package bot

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-telegram/bot/models"

	"github.com/feytox/penguin-bot/internal/llm"
	"github.com/feytox/penguin-bot/internal/llm/registry"
	"github.com/feytox/penguin-bot/internal/secrets"
	"github.com/feytox/penguin-bot/internal/store"
)

type fakeLLMClient struct {
	reqs []llm.Request
	fn   func(req llm.Request) (llm.Response, error)
}

func (f *fakeLLMClient) Complete(_ context.Context, req llm.Request) (llm.Response, error) {
	f.reqs = append(f.reqs, req)

	return f.fn(req)
}

type fakeLLMRegistry struct {
	client      llm.Client
	invalidated []string
}

func (r *fakeLLMRegistry) Client(_ context.Context, _ registry.Provider) (llm.Client, error) {
	return r.client, nil
}

func (r *fakeLLMRegistry) Invalidate(providerID string) {
	r.invalidated = append(r.invalidated, providerID)
}

func makeValidPNG(t *testing.T) []byte {
	t.Helper()

	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	img.SetRGBA(0, 0, color.RGBA{R: 255, G: 0, B: 0, A: 255})

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode() error = %v", err)
	}

	return buf.Bytes()
}

func newTestAIBotEnv(t *testing.T, allowedID int64, llmClient llm.Client) (*Handler, *fakeAPI, *store.Store, *fakeHub) {
	t.Helper()

	box, err := secrets.New(bytes.Repeat([]byte{0x55}, secrets.KeySize))
	if err != nil {
		t.Fatalf("secrets.New() error = %v", err)
	}

	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "ai.db"), store.WithEncryptionBox(box))
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}

	t.Cleanup(func() {
		_ = st.Close()
	})

	api := &fakeAPI{}
	h := &fakeHub{
		online:     make(map[string]bool),
		screenshot: makeValidPNG(t),
	}
	reg := &fakeLLMRegistry{client: llmClient}

	handler, err := NewHandler(api, st, h, Config{
		AllowedUserIDs: []int64{allowedID},
		PublicWSURL:    "wss://10.0.0.1:8443/ws",
		LLMRegistry:    reg,
	}, nil)
	if err != nil {
		t.Fatalf("NewHandler() error = %v", err)
	}

	return handler, api, st, h
}

func TestProviderAndModelDialogDeletesAPIKeyMessage(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	const uid int64 = 7001

	handler, api, st, _ := newTestAIBotEnv(t, uid, &fakeLLMClient{})

	handler.HandleUpdate(ctx, &models.Update{
		CallbackQuery: &models.CallbackQuery{
			ID:   "cb-add-prov",
			From: models.User{ID: uid},
			Data: cbProviderAdd + string(registry.ProviderOpenRouter),
			Message: models.MaybeInaccessibleMessage{
				Message: &models.Message{ID: 50, Chat: models.Chat{ID: uid}},
			},
		},
	})

	handler.HandleUpdate(ctx, &models.Update{
		Message: &models.Message{ID: 51, Chat: models.Chat{ID: uid}, From: &models.User{ID: uid}, Text: "My OR"},
	})
	handler.HandleUpdate(ctx, &models.Update{
		Message: &models.Message{ID: 52, Chat: models.Chat{ID: uid}, From: &models.User{ID: uid}, Text: "-"},
	})
	handler.HandleUpdate(ctx, &models.Update{
		Message: &models.Message{ID: 53, Chat: models.Chat{ID: uid}, From: &models.User{ID: uid}, Text: "sk-or-secret-9999"},
	})

	deletedKey := false

	for _, id := range api.deletedIDs {
		if id == 53 {
			deletedKey = true
		}
	}

	if !deletedKey {
		t.Fatalf("expected API key message 53 to be deleted, deletedIDs = %v", api.deletedIDs)
	}

	handler.HandleUpdate(ctx, &models.Update{
		Message: &models.Message{ID: 54, Chat: models.Chat{ID: uid}, From: &models.User{ID: uid}, Text: "google/gemini-2.5-flash"},
	})
	handler.HandleUpdate(ctx, &models.Update{
		Message: &models.Message{ID: 55, Chat: models.Chat{ID: uid}, From: &models.User{ID: uid}, Text: "Gemini Flash"},
	})

	modelsList, err := st.ListModels(ctx, uid)
	if err != nil || len(modelsList) != 1 {
		t.Fatalf("ListModels() = %v, %v, want 1 model", modelsList, err)
	}

	if modelsList[0].DisplayName != "Gemini Flash" || modelsList[0].Name != "google/gemini-2.5-flash" {
		t.Fatalf("unexpected model = %+v", modelsList[0])
	}
}

func TestScreenshotAIAndInPlaceRegenerationAfterLaterMessages(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	const uid int64 = 7002

	callCount := 0
	failNext := false

	fakeClient := &fakeLLMClient{
		fn: func(req llm.Request) (llm.Response, error) {
			callCount++

			if failNext {
				return llm.Response{}, errors.New("provider overloaded")
			}

			return llm.Response{Text: "Answer #" + req.Model + " #" + string(rune('0'+callCount))}, nil
		},
	}

	handler, api, st, h := newTestAIBotEnv(t, uid, fakeClient)

	clientInfo, _, err := st.CreateClient(ctx, uid, "laptop")
	if err != nil {
		t.Fatalf("CreateClient() error = %v", err)
	}

	h.online[clientInfo.ID] = true

	p, err := st.CreateProvider(ctx, uid, "openrouter", "OR", "", "sk-or-secret-1234")
	if err != nil {
		t.Fatalf("CreateProvider() error = %v", err)
	}

	m1, err := st.CreateModel(ctx, uid, p.ID, "model-primary", "Primary", nil, 0)
	if err != nil {
		t.Fatalf("CreateModel(m1) error = %v", err)
	}

	m2, err := st.CreateModel(ctx, uid, p.ID, "model-secondary", "Secondary", nil, 0)
	if err != nil {
		t.Fatalf("CreateModel(m2) error = %v", err)
	}

	handler.HandleUpdate(ctx, &models.Update{
		Message: &models.Message{ID: 10, Chat: models.Chat{ID: uid}, From: &models.User{ID: uid}, Text: btnScreenshotAI},
	})

	if len(api.sentMessages) == 0 || len(api.editedMessages) < 2 {
		t.Fatalf("expected status message and edited AI answer, sent=%d edited=%d", len(api.sentMessages), len(api.editedMessages))
	}

	if api.editedMessages[0].ReplyMarkup != nil {
		t.Fatalf("expected untyped nil ReplyMarkup on thinking status edit, got %#v", api.editedMessages[0].ReplyMarkup)
	}

	answerMsgID := api.editedMessages[len(api.editedMessages)-1].MessageID
	answerEdit := api.editedMessages[len(api.editedMessages)-1]

	if !strings.Contains(answerEdit.Text, "<b>Primary</b>") || !strings.Contains(answerEdit.Text, "Answer #model-primary #1") {
		t.Fatalf("unexpected initial answer: %s", answerEdit.Text)
	}

	kb, ok := answerEdit.ReplyMarkup.(*models.InlineKeyboardMarkup)
	if !ok || len(kb.InlineKeyboard) != 1 || len(kb.InlineKeyboard[0]) != 2 {
		t.Fatalf("expected [Повторить] [Другая модель] row, got %+v", answerEdit.ReplyMarkup)
	}

	regenSameData := kb.InlineKeyboard[0][0].CallbackData
	regenPickData := kb.InlineKeyboard[0][1].CallbackData
	genID := strings.TrimPrefix(regenSameData, cbRegenSame)

	handler.HandleUpdate(ctx, &models.Update{
		Message: &models.Message{ID: 20, Chat: models.Chat{ID: uid}, From: &models.User{ID: uid}, Text: btnSettings},
	})

	handler.HandleUpdate(ctx, &models.Update{
		CallbackQuery: &models.CallbackQuery{
			ID:   "cb-pick",
			From: models.User{ID: uid},
			Data: regenPickData,
			Message: models.MaybeInaccessibleMessage{
				Message: &models.Message{ID: answerMsgID, Chat: models.Chat{ID: uid}},
			},
		},
	})

	if len(api.editedMarkups) != 1 {
		t.Fatalf("expected EditMessageReplyMarkup for picker, got %d", len(api.editedMarkups))
	}

	handler.HandleUpdate(ctx, &models.Update{
		CallbackQuery: &models.CallbackQuery{
			ID:   "cb-regen-m2",
			From: models.User{ID: uid},
			Data: cbRegenModel + genID + ":" + m2.ID,
			Message: models.MaybeInaccessibleMessage{
				Message: &models.Message{ID: answerMsgID, Chat: models.Chat{ID: uid}},
			},
		},
	})

	lastEdit := api.editedMessages[len(api.editedMessages)-1]
	if lastEdit.MessageID != answerMsgID {
		t.Fatalf("expected in-place edit of msg %d, edited %d", answerMsgID, lastEdit.MessageID)
	}

	if !strings.Contains(lastEdit.Text, "<b>Secondary</b>") || !strings.Contains(lastEdit.Text, "Answer #model-secondary #2") {
		t.Fatalf("unexpected regenerated answer: %s", lastEdit.Text)
	}

	if len(fakeClient.reqs) != 2 || len(fakeClient.reqs[1].Messages[0].Images) != 1 {
		t.Fatalf("expected cached image to be sent on regeneration")
	}

	if fakeClient.reqs[0].System != store.DefaultPromptBody || fakeClient.reqs[0].Messages[0].Content != "" {
		t.Fatalf("expected prompt in System and image-only user message, got system=%q content=%q", fakeClient.reqs[0].System, fakeClient.reqs[0].Messages[0].Content)
	}

	failNext = true

	handler.HandleUpdate(ctx, &models.Update{
		CallbackQuery: &models.CallbackQuery{
			ID:   "cb-regen-fail",
			From: models.User{ID: uid},
			Data: cbRegenModel + genID + ":" + m1.ID,
			Message: models.MaybeInaccessibleMessage{
				Message: &models.Message{ID: answerMsgID, Chat: models.Chat{ID: uid}},
			},
		},
	})

	errEdit := api.editedMessages[len(api.editedMessages)-1]
	if errEdit.MessageID != answerMsgID {
		t.Fatalf("expected failed regen to restore msg %d, got %d", answerMsgID, errEdit.MessageID)
	}

	if !strings.Contains(errEdit.Text, "Answer #model-secondary #2") || !strings.Contains(errEdit.Text, "Ошибка (Primary)") {
		t.Fatalf("expected previous answer preserved with error note, got: %s", errEdit.Text)
	}
}

func TestPromptDialogCancelAndStaleRegen(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	const uid int64 = 7003

	handler, api, st, _ := newTestAIBotEnv(t, uid, &fakeLLMClient{})

	handler.HandleUpdate(ctx, &models.Update{
		CallbackQuery: &models.CallbackQuery{
			ID:   "cb-prm-new",
			From: models.User{ID: uid},
			Data: cbPromptNew,
			Message: models.MaybeInaccessibleMessage{
				Message: &models.Message{ID: 1, Chat: models.Chat{ID: uid}},
			},
		},
	})

	handler.HandleUpdate(ctx, &models.Update{
		Message: &models.Message{ID: 2, Chat: models.Chat{ID: uid}, From: &models.User{ID: uid}, Text: "/cancel"},
	})

	if handler.dialogs.has(uid) {
		t.Fatalf("expected dialog to be canceled")
	}

	handler.HandleUpdate(ctx, &models.Update{
		CallbackQuery: &models.CallbackQuery{
			ID:   "cb-prm-new-2",
			From: models.User{ID: uid},
			Data: cbPromptNew,
			Message: models.MaybeInaccessibleMessage{
				Message: &models.Message{ID: 1, Chat: models.Chat{ID: uid}},
			},
		},
	})

	handler.HandleUpdate(ctx, &models.Update{
		Message: &models.Message{ID: 3, Chat: models.Chat{ID: uid}, From: &models.User{ID: uid}, Text: "Code"},
	})
	handler.HandleUpdate(ctx, &models.Update{
		Message: &models.Message{ID: 4, Chat: models.Chat{ID: uid}, From: &models.User{ID: uid}, Text: "Explain code on screen"},
	})

	prompts, err := st.ListPrompts(ctx, uid)
	if err != nil || len(prompts) != 1 || prompts[0].Name != "Code" {
		t.Fatalf("ListPrompts() = %v, %v", prompts, err)
	}

	handler.HandleUpdate(ctx, &models.Update{
		CallbackQuery: &models.CallbackQuery{
			ID:   "cb-stale",
			From: models.User{ID: uid},
			Data: cbRegenSame + "nonexistent",
			Message: models.MaybeInaccessibleMessage{
				Message: &models.Message{ID: 99, Chat: models.Chat{ID: uid}},
			},
		},
	})

	if len(api.editedMarkups) != 1 {
		t.Fatalf("expected stale regen to clear reply markup")
	}
}

func TestInitialAIFailureAllowsSwitchingModelInPlace(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	const uid int64 = 7004

	fakeClient := &fakeLLMClient{
		fn: func(req llm.Request) (llm.Response, error) {
			if req.Model == "bad-model" {
				return llm.Response{}, &llm.Error{Provider: "OpenRouter", Status: 503, Message: "Provider returned error"}
			}

			return llm.Response{Text: "Recovered answer"}, nil
		},
	}

	handler, api, st, h := newTestAIBotEnv(t, uid, fakeClient)

	clientInfo, _, err := st.CreateClient(ctx, uid, "laptop")
	if err != nil {
		t.Fatalf("CreateClient() error = %v", err)
	}

	h.online[clientInfo.ID] = true

	p, err := st.CreateProvider(ctx, uid, "openrouter", "OR", "", "sk-or-secret-1234")
	if err != nil {
		t.Fatalf("CreateProvider() error = %v", err)
	}

	if _, createErr := st.CreateModel(ctx, uid, p.ID, "bad-model", "BadModel", nil, 0); createErr != nil {
		t.Fatalf("CreateModel(bad) error = %v", createErr)
	}

	goodModel, err := st.CreateModel(ctx, uid, p.ID, "good-model", "GoodModel", nil, 0)
	if err != nil {
		t.Fatalf("CreateModel(good) error = %v", err)
	}

	handler.HandleUpdate(ctx, &models.Update{
		Message: &models.Message{ID: 1, Chat: models.Chat{ID: uid}, From: &models.User{ID: uid}, Text: btnScreenshotAI},
	})

	errEdit := api.editedMessages[len(api.editedMessages)-1]
	if !strings.Contains(errEdit.Text, "Ошибка (BadModel)") {
		t.Fatalf("expected error message, got: %s", errEdit.Text)
	}

	kb, ok := errEdit.ReplyMarkup.(*models.InlineKeyboardMarkup)
	if !ok || len(kb.InlineKeyboard) != 1 || len(kb.InlineKeyboard[0]) != 2 {
		t.Fatalf("expected regen buttons on initial error, got %#v", errEdit.ReplyMarkup)
	}

	genID := strings.TrimPrefix(kb.InlineKeyboard[0][0].CallbackData, cbRegenSame)

	handler.HandleUpdate(ctx, &models.Update{
		CallbackQuery: &models.CallbackQuery{
			ID:   "cb-switch",
			From: models.User{ID: uid},
			Data: cbRegenModel + genID + ":" + goodModel.ID,
			Message: models.MaybeInaccessibleMessage{
				Message: &models.Message{ID: errEdit.MessageID, Chat: models.Chat{ID: uid}},
			},
		},
	})

	recovered := api.editedMessages[len(api.editedMessages)-1]
	if recovered.MessageID != errEdit.MessageID {
		t.Fatalf("expected in-place edit of msg %d, got %d", errEdit.MessageID, recovered.MessageID)
	}

	if !strings.Contains(recovered.Text, "<b>GoodModel</b>") || !strings.Contains(recovered.Text, "Recovered answer") {
		t.Fatalf("unexpected recovered text: %s", recovered.Text)
	}
}
