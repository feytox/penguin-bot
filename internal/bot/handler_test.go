package bot

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/feytox/penguin-bot/internal/store"
)

type fakeAPI struct {
	sentMessages   []*tgbot.SendMessageParams
	editedMessages []*tgbot.EditMessageTextParams
	editedMarkups  []*tgbot.EditMessageReplyMarkupParams
	deletedIDs     []int
	sentPhotos     [][]byte
	sentDocuments  [][]byte
	chatActions    []models.ChatAction
	callbackAnws   []string
}

func (f *fakeAPI) SendMessage(_ context.Context, params *tgbot.SendMessageParams) (*models.Message, error) {
	f.sentMessages = append(f.sentMessages, params)

	return &models.Message{ID: len(f.sentMessages)}, nil
}

func (f *fakeAPI) EditMessageText(_ context.Context, params *tgbot.EditMessageTextParams) (*models.Message, error) {
	f.editedMessages = append(f.editedMessages, params)

	return &models.Message{ID: params.MessageID}, nil
}

func (f *fakeAPI) EditMessageReplyMarkup(_ context.Context, params *tgbot.EditMessageReplyMarkupParams) (*models.Message, error) {
	f.editedMarkups = append(f.editedMarkups, params)

	return &models.Message{ID: params.MessageID}, nil
}

func (f *fakeAPI) DeleteMessage(_ context.Context, params *tgbot.DeleteMessageParams) (bool, error) {
	f.deletedIDs = append(f.deletedIDs, params.MessageID)

	return true, nil
}

func (f *fakeAPI) SendPhoto(_ context.Context, params *tgbot.SendPhotoParams) (*models.Message, error) {
	upload, ok := params.Photo.(*models.InputFileUpload)
	if ok {
		data, _ := io.ReadAll(upload.Data)
		f.sentPhotos = append(f.sentPhotos, data)
	}

	return &models.Message{ID: 100}, nil
}

func (f *fakeAPI) SendDocument(_ context.Context, params *tgbot.SendDocumentParams) (*models.Message, error) {
	upload, ok := params.Document.(*models.InputFileUpload)
	if ok {
		data, _ := io.ReadAll(upload.Data)
		f.sentDocuments = append(f.sentDocuments, data)
	}

	return &models.Message{ID: 200}, nil
}

func (f *fakeAPI) SendChatAction(_ context.Context, params *tgbot.SendChatActionParams) (bool, error) {
	f.chatActions = append(f.chatActions, params.Action)

	return true, nil
}

func (f *fakeAPI) AnswerCallbackQuery(_ context.Context, params *tgbot.AnswerCallbackQueryParams) (bool, error) {
	f.callbackAnws = append(f.callbackAnws, params.Text)

	return true, nil
}

type fakeHub struct {
	online       map[string]bool
	screenshot   []byte
	err          error
	disconnected []string
}

func (f *fakeHub) RequestScreenshot(_ context.Context, _ string) ([]byte, error) {
	if f.err != nil {
		return nil, f.err
	}

	return f.screenshot, nil
}

func (f *fakeHub) IsOnline(clientID string) bool {
	return f.online[clientID]
}

func (f *fakeHub) Disconnect(clientID string) {
	delete(f.online, clientID)
	f.disconnected = append(f.disconnected, clientID)
}

func newTestBotEnv(t *testing.T, allowedID int64) (*Handler, *fakeAPI, *store.Store, *fakeHub) {
	t.Helper()

	s, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "bot.db"))
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}

	t.Cleanup(func() {
		_ = s.Close()
	})

	api := &fakeAPI{}
	h := &fakeHub{
		online:     make(map[string]bool),
		screenshot: []byte("png-image-data"),
	}

	handler, err := NewHandler(api, s, h, Config{
		AllowedUserIDs: []int64{allowedID},
		PublicWSURL:    "wss://10.0.0.1:8443/ws",
		CertPin:        "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789",
	}, nil)
	if err != nil {
		t.Fatalf("NewHandler() error = %v", err)
	}

	return handler, api, s, h
}

func TestWhitelistSilentlyIgnoresStranger(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	handler, api, _, _ := newTestBotEnv(t, 1001)

	handler.HandleUpdate(ctx, &models.Update{
		Message: &models.Message{
			Chat: models.Chat{ID: 9999},
			From: &models.User{ID: 9999},
			Text: "/start",
		},
	})

	handler.HandleUpdate(ctx, &models.Update{
		CallbackQuery: &models.CallbackQuery{
			ID:   "cb-1",
			From: models.User{ID: 9999},
			Data: cbSettings,
		},
	})

	if len(api.sentMessages) != 0 || len(api.editedMessages) != 0 || len(api.callbackAnws) != 0 {
		t.Fatalf("expected zero responses to non-whitelisted user")
	}
}

func TestStartUsesSingleRowReplyKeyboard(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	handler, api, _, _ := newTestBotEnv(t, 1001)

	handler.HandleUpdate(ctx, &models.Update{
		Message: &models.Message{
			Chat: models.Chat{ID: 1001},
			From: &models.User{ID: 1001},
			Text: "/start",
		},
	})

	if len(api.sentMessages) != 1 {
		t.Fatalf("sentMessages = %d, want 1", len(api.sentMessages))
	}

	kb, ok := api.sentMessages[0].ReplyMarkup.(*models.ReplyKeyboardMarkup)
	if !ok {
		t.Fatalf("expected ReplyKeyboardMarkup")
	}

	if len(kb.Keyboard) != 1 || len(kb.Keyboard[0]) != 3 {
		t.Fatalf("expected 1 row with 3 buttons, got %d rows, %d buttons", len(kb.Keyboard), len(kb.Keyboard[0]))
	}
}

func TestPairingScreenshotAndFormatToggleFlow(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	const uid int64 = 5005

	handler, api, st, h := newTestBotEnv(t, uid)

	handler.HandleUpdate(ctx, &models.Update{
		CallbackQuery: &models.CallbackQuery{
			ID:   "cb-add",
			From: models.User{ID: uid},
			Data: cbAddClient,
			Message: models.MaybeInaccessibleMessage{
				Message: &models.Message{ID: 10, Chat: models.Chat{ID: uid}},
			},
		},
	})

	if len(api.sentMessages) != 1 {
		t.Fatalf("expected 1 pairing message, got %d", len(api.sentMessages))
	}

	pairingText := api.sentMessages[0].Text
	if !strings.Contains(pairingText, "penguin-client setup --server wss://10.0.0.1:8443/ws --token ") || !strings.Contains(pairingText, "--pin abcdef") {
		t.Fatalf("unexpected pairing command message: %s", pairingText)
	}

	clients, err := st.ListClients(ctx, uid)
	if err != nil || len(clients) != 1 {
		t.Fatalf("ListClients() = %v, %v", clients, err)
	}

	h.online[clients[0].ID] = true

	handler.HandleUpdate(ctx, &models.Update{
		Message: &models.Message{
			Chat: models.Chat{ID: uid},
			From: &models.User{ID: uid},
			Text: btnScreenshot,
		},
	})

	if len(api.sentPhotos) != 1 || string(api.sentPhotos[0]) != "png-image-data" {
		t.Fatalf("expected 1 sent photo, got %d", len(api.sentPhotos))
	}

	handler.HandleUpdate(ctx, &models.Update{
		CallbackQuery: &models.CallbackQuery{
			ID:   "cb-fmt",
			From: models.User{ID: uid},
			Data: cbToggleFormat,
			Message: models.MaybeInaccessibleMessage{
				Message: &models.Message{ID: 10, Chat: models.Chat{ID: uid}},
			},
		},
	})

	handler.HandleUpdate(ctx, &models.Update{
		Message: &models.Message{
			Chat: models.Chat{ID: uid},
			From: &models.User{ID: uid},
			Text: btnScreenshot,
		},
	})

	if len(api.sentDocuments) != 1 || string(api.sentDocuments[0]) != "png-image-data" {
		t.Fatalf("expected 1 sent document after toggle, got %d", len(api.sentDocuments))
	}

	handler.HandleUpdate(ctx, &models.Update{
		CallbackQuery: &models.CallbackQuery{
			ID:   "cb-revoke",
			From: models.User{ID: uid},
			Data: cbRevokePrefix + clients[0].ID,
			Message: models.MaybeInaccessibleMessage{
				Message: &models.Message{ID: 10, Chat: models.Chat{ID: uid}},
			},
		},
	})

	if len(h.disconnected) != 1 || h.disconnected[0] != clients[0].ID {
		t.Fatalf("expected hub.Disconnect(%s), got %v", clients[0].ID, h.disconnected)
	}

	handler.HandleUpdate(ctx, &models.Update{
		CallbackQuery: &models.CallbackQuery{
			ID:   "cb-del",
			From: models.User{ID: uid},
			Data: cbDeleteMsg,
			Message: models.MaybeInaccessibleMessage{
				Message: &models.Message{ID: 1, Chat: models.Chat{ID: uid}},
			},
		},
	})

	if len(api.deletedIDs) != 1 || api.deletedIDs[0] != 1 {
		t.Fatalf("expected deleted message 1, got %v", api.deletedIDs)
	}
}
