package bot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"strings"
	"time"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/feytox/penguin-bot/internal/hub"
	"github.com/feytox/penguin-bot/internal/llm"
	"github.com/feytox/penguin-bot/internal/llm/registry"
	"github.com/feytox/penguin-bot/internal/store"
)

const (
	btnScreenshot = "Скриншот"
	btnSettings   = "Настройки"

	cbSettings     = "settings"
	cbToggleFormat = "toggle_format"
	cbClients      = "clients"
	cbAddClient    = "add_client"
	cbRevokeMenu   = "revoke_menu"
	cbSelectPrefix = "select:"
	cbRevokePrefix = "revoke:"
	cbDeleteMsg    = "delete_msg"

	defaultScreenshotTimeout = 20 * time.Second
)

type API interface {
	SendMessage(ctx context.Context, params *tgbot.SendMessageParams) (*models.Message, error)
	EditMessageText(ctx context.Context, params *tgbot.EditMessageTextParams) (*models.Message, error)
	EditMessageReplyMarkup(ctx context.Context, params *tgbot.EditMessageReplyMarkupParams) (*models.Message, error)
	DeleteMessage(ctx context.Context, params *tgbot.DeleteMessageParams) (bool, error)
	SendPhoto(ctx context.Context, params *tgbot.SendPhotoParams) (*models.Message, error)
	SendDocument(ctx context.Context, params *tgbot.SendDocumentParams) (*models.Message, error)
	SendChatAction(ctx context.Context, params *tgbot.SendChatActionParams) (bool, error)
	AnswerCallbackQuery(ctx context.Context, params *tgbot.AnswerCallbackQueryParams) (bool, error)
}

type Store interface {
	CreateClient(ctx context.Context, ownerTGID int64, name string) (store.Client, string, error)
	ListClients(ctx context.Context, ownerTGID int64) ([]store.Client, error)
	GetClient(ctx context.Context, ownerTGID int64, clientID string) (store.Client, error)
	RevokeClient(ctx context.Context, ownerTGID int64, clientID string) error
	GetUserSettings(ctx context.Context, tgUserID int64) (store.UserSettings, error)
	SetActiveClient(ctx context.Context, tgUserID int64, clientID string) error
	SetSendAsDocument(ctx context.Context, tgUserID int64, asDocument bool) error
	CreateProvider(ctx context.Context, ownerTGID int64, kind, name, baseURL, apiKey string) (store.Provider, error)
	UpdateProvider(ctx context.Context, ownerTGID int64, providerID, name, baseURL, apiKey string) (store.Provider, error)
	DeleteProvider(ctx context.Context, ownerTGID int64, providerID string) error
	ListProviders(ctx context.Context, ownerTGID int64) ([]store.Provider, error)
	CreateModel(ctx context.Context, ownerTGID int64, providerID, name, displayName string, temperature *float64, maxTokens int64) (store.Model, error)
	UpdateModel(ctx context.Context, ownerTGID int64, modelID, name, displayName string, temperature *float64, maxTokens int64) (store.Model, error)
	DeleteModel(ctx context.Context, ownerTGID int64, modelID string) error
	ListModels(ctx context.Context, ownerTGID int64) ([]store.Model, error)
	ListModelsByProvider(ctx context.Context, ownerTGID int64, providerID string) ([]store.Model, error)
	GetModel(ctx context.Context, ownerTGID int64, modelID string) (store.Model, error)
	GetModelWithProvider(ctx context.Context, ownerTGID int64, modelID string) (store.Model, store.Provider, error)
	SetActiveModel(ctx context.Context, tgUserID int64, modelID string) error
	EnsureDefaultPrompt(ctx context.Context, ownerTGID int64) (store.Prompt, error)
	CreatePrompt(ctx context.Context, ownerTGID int64, name, body string) (store.Prompt, error)
	UpdatePrompt(ctx context.Context, ownerTGID int64, promptID, name, body string) (store.Prompt, error)
	DeletePrompt(ctx context.Context, ownerTGID int64, promptID string) error
	ListPrompts(ctx context.Context, ownerTGID int64) ([]store.Prompt, error)
	GetPrompt(ctx context.Context, ownerTGID int64, promptID string) (store.Prompt, error)
	SetActivePrompt(ctx context.Context, tgUserID int64, promptID string) error
}

type Hub interface {
	RequestScreenshot(ctx context.Context, clientID string) ([]byte, error)
	IsOnline(clientID string) bool
	Disconnect(clientID string)
}

type LLMRegistry interface {
	Client(ctx context.Context, p registry.Provider) (llm.Client, error)
	Invalidate(providerID string)
}

type Config struct {
	AllowedUserIDs    []int64
	PublicWSURL       string
	CertPin           string
	ScreenshotTimeout time.Duration
	LLMTimeout        time.Duration
	LLMRegistry       LLMRegistry
}

type Handler struct {
	api               API
	store             Store
	hub               Hub
	llmReg            LLMRegistry
	logger            *slog.Logger
	allowed           map[int64]struct{}
	publicWSURL       string
	certPin           string
	screenshotTimeout time.Duration
	llmTimeout        time.Duration
	dialogs           *dialogStore
	gens              *genCache
	now               func() time.Time
}

func NewHandler(api API, st Store, h Hub, cfg Config, logger *slog.Logger) (*Handler, error) {
	if api == nil {
		return nil, errors.New("telegram api is required")
	}

	if st == nil {
		return nil, errors.New("store is required")
	}

	if h == nil {
		return nil, errors.New("hub is required")
	}

	if len(cfg.AllowedUserIDs) == 0 {
		return nil, errors.New("at least one allowed user id is required")
	}

	if logger == nil {
		logger = slog.Default()
	}

	allowed := make(map[int64]struct{}, len(cfg.AllowedUserIDs))
	for _, id := range cfg.AllowedUserIDs {
		allowed[id] = struct{}{}
	}

	timeout := cfg.ScreenshotTimeout
	if timeout <= 0 {
		timeout = defaultScreenshotTimeout
	}

	llmTimeout := cfg.LLMTimeout
	if llmTimeout <= 0 {
		llmTimeout = defaultLLMTMO
	}

	nowFn := time.Now

	return &Handler{
		api:               api,
		store:             st,
		hub:               h,
		llmReg:            cfg.LLMRegistry,
		logger:            logger,
		allowed:           allowed,
		publicWSURL:       cfg.PublicWSURL,
		certPin:           cfg.CertPin,
		screenshotTimeout: timeout,
		llmTimeout:        llmTimeout,
		dialogs:           newDialogStore(nowFn),
		gens:              newGenCache(maxGenCache),
		now:               nowFn,
	}, nil
}

func (h *Handler) IsAllowed(userID int64) bool {
	_, ok := h.allowed[userID]

	return ok
}

func (h *Handler) HandleUpdate(ctx context.Context, update *models.Update) {
	if update == nil {
		return
	}

	if update.CallbackQuery != nil {
		if !h.IsAllowed(update.CallbackQuery.From.ID) {
			return
		}

		h.handleCallback(ctx, update.CallbackQuery)

		return
	}

	if update.Message != nil && update.Message.From != nil {
		if !h.IsAllowed(update.Message.From.ID) {
			return
		}

		h.handleMessage(ctx, update.Message)
	}
}

func (h *Handler) handleMessage(ctx context.Context, msg *models.Message) {
	text := strings.TrimSpace(msg.Text)
	if text == "" {
		return
	}

	userID := msg.From.ID
	chatID := msg.Chat.ID

	if text == "/cancel" {
		if h.dialogs.cancel(userID) {
			h.sendText(ctx, chatID, "Отменено.")
		} else {
			h.sendText(ctx, chatID, "Нечего отменять.")
		}

		return
	}

	if isMainActionOrCommand(text) {
		h.dialogs.cancel(userID)
	} else if h.dialogs.has(userID) {
		h.handleDialogAnswer(ctx, msg)

		return
	}

	switch {
	case text == "/start":
		h.handleStart(ctx, userID, chatID)
	case text == btnScreenshot || text == "/screenshot" || text == "/screen":
		h.handleScreenshot(ctx, userID, chatID)
	case text == btnScreenshotAI || text == "/ai":
		h.handleScreenshotAI(ctx, userID, chatID)
	case text == btnSettings || text == "/settings":
		h.sendSettingsMessage(ctx, userID, chatID)
	case strings.HasPrefix(text, "/add"):
		name := strings.TrimSpace(strings.TrimPrefix(text, "/add"))
		h.handleAddClientCommand(ctx, userID, chatID, name)
	}
}

func isMainActionOrCommand(text string) bool {
	return strings.HasPrefix(text, "/") ||
		text == btnScreenshot ||
		text == btnScreenshotAI ||
		text == btnSettings
}

func (h *Handler) handleStart(ctx context.Context, userID, chatID int64) {
	statusLine := h.activeClientSummary(ctx, userID)
	text := "Пульт готов.\n" + statusLine

	_, err := h.api.SendMessage(ctx, &tgbot.SendMessageParams{
		ChatID:      chatID,
		Text:        text,
		ReplyMarkup: mainReplyKeyboard(),
	})
	if err != nil {
		h.logger.Error("send start message failed", "err", err)
	}
}

func (h *Handler) handleScreenshot(ctx context.Context, userID, chatID int64) {
	settings, err := h.store.GetUserSettings(ctx, userID)
	if err != nil {
		h.logger.Error("load user settings failed", "user_id", userID, "err", err)
		h.sendText(ctx, chatID, "Не удалось прочитать настройки.")

		return
	}

	if settings.ActiveClientID == "" {
		h.sendText(ctx, chatID, "Нет подключенного клиента. Открой Настройки -> Клиенты -> Добавить клиент.")

		return
	}

	clientInfo, err := h.store.GetClient(ctx, userID, settings.ActiveClientID)
	if err != nil {
		h.logger.Error("load active client failed", "client_id", settings.ActiveClientID, "err", err)
		h.sendText(ctx, chatID, "Активный клиент не найден. Выбери клиент в Настройках.")

		return
	}

	if !h.hub.IsOnline(clientInfo.ID) {
		h.sendText(ctx, chatID, fmt.Sprintf("Клиент %s сейчас офлайн.", clientInfo.Name))

		return
	}

	action := models.ChatActionUploadPhoto
	if settings.SendAsDocument {
		action = models.ChatActionUploadDocument
	}

	_, _ = h.api.SendChatAction(ctx, &tgbot.SendChatActionParams{
		ChatID: chatID,
		Action: action,
	})

	reqCtx, cancel := context.WithTimeout(ctx, h.screenshotTimeout)
	imgBytes, err := h.hub.RequestScreenshot(reqCtx, clientInfo.ID)

	cancel()

	if err != nil {
		h.logger.Warn("screenshot request failed", "client_id", clientInfo.ID, "err", err)
		h.sendText(ctx, chatID, formatScreenshotError(clientInfo.Name, err))

		return
	}

	filename := fmt.Sprintf("screenshot-%s.png", h.now().UTC().Format("20060102-150405"))
	upload := &models.InputFileUpload{
		Filename: filename,
		Data:     bytes.NewReader(imgBytes),
	}

	if settings.SendAsDocument {
		_, err = h.api.SendDocument(ctx, &tgbot.SendDocumentParams{
			ChatID:   chatID,
			Document: upload,
		})
	} else {
		_, err = h.api.SendPhoto(ctx, &tgbot.SendPhotoParams{
			ChatID: chatID,
			Photo:  upload,
		})
	}

	if err != nil {
		h.logger.Error("send screenshot to telegram failed", "as_document", settings.SendAsDocument, "err", err)
		h.sendText(ctx, chatID, "Скриншот получен, но не удалось отправить его в Telegram.")
	}
}

func (h *Handler) handleAddClientCommand(ctx context.Context, userID, chatID int64, name string) {
	if name == "" {
		generated, err := h.nextClientName(ctx, userID)
		if err != nil {
			h.logger.Error("generate client name failed", "err", err)
			h.sendText(ctx, chatID, "Не удалось создать клиента.")

			return
		}

		name = generated
	}

	c, token, err := h.store.CreateClient(ctx, userID, name)
	if err != nil {
		h.logger.Error("create client failed", "err", err)
		h.sendText(ctx, chatID, "Не удалось создать клиента.")

		return
	}

	h.sendPairingInstructions(ctx, chatID, c.Name, token)
}

func (h *Handler) handleCallback(ctx context.Context, cb *models.CallbackQuery) {
	userID := cb.From.ID
	data := cb.Data

	chatID, msgID, hasMsg := callbackTarget(cb)

	if data == cbDeleteMsg {
		h.answerCallback(ctx, cb.ID, "")

		if hasMsg {
			_, _ = h.api.DeleteMessage(ctx, &tgbot.DeleteMessageParams{
				ChatID:    chatID,
				MessageID: msgID,
			})
		}

		return
	}

	if !hasMsg {
		h.answerCallback(ctx, cb.ID, "")

		return
	}

	if h.handleRegenCallback(ctx, cb, userID, chatID, msgID, data) {
		return
	}

	if h.handleLLMSettingsCallback(ctx, cb, userID, chatID, msgID, data) {
		return
	}

	switch {
	case data == cbSettings:
		h.answerCallback(ctx, cb.ID, "")
		h.editSettingsView(ctx, userID, chatID, msgID)
	case data == cbToggleFormat:
		settings, err := h.store.GetUserSettings(ctx, userID)
		if err != nil {
			h.answerCallback(ctx, cb.ID, "Ошибка чтения настроек")

			return
		}

		if err := h.store.SetSendAsDocument(ctx, userID, !settings.SendAsDocument); err != nil {
			h.answerCallback(ctx, cb.ID, "Не удалось сохранить формат")

			return
		}

		h.answerCallback(ctx, cb.ID, "Формат обновлен")
		h.editSettingsView(ctx, userID, chatID, msgID)
	case data == cbClients:
		h.answerCallback(ctx, cb.ID, "")
		h.editClientsView(ctx, userID, chatID, msgID)
	case data == cbAddClient:
		name, err := h.nextClientName(ctx, userID)
		if err != nil {
			h.answerCallback(ctx, cb.ID, "Не удалось создать клиента")

			return
		}

		c, token, err := h.store.CreateClient(ctx, userID, name)
		if err != nil {
			h.answerCallback(ctx, cb.ID, "Не удалось создать клиента")

			return
		}

		h.answerCallback(ctx, cb.ID, "Клиент добавлен")
		h.editClientsView(ctx, userID, chatID, msgID)
		h.sendPairingInstructions(ctx, chatID, c.Name, token)
	case data == cbRevokeMenu:
		h.answerCallback(ctx, cb.ID, "")
		h.editRevokeView(ctx, userID, chatID, msgID)
	case strings.HasPrefix(data, cbSelectPrefix):
		clientID := strings.TrimPrefix(data, cbSelectPrefix)
		if err := h.store.SetActiveClient(ctx, userID, clientID); err != nil {
			h.answerCallback(ctx, cb.ID, "Клиент не найден")

			return
		}

		h.answerCallback(ctx, cb.ID, "Активный клиент изменен")
		h.editClientsView(ctx, userID, chatID, msgID)
	case strings.HasPrefix(data, cbRevokePrefix):
		clientID := strings.TrimPrefix(data, cbRevokePrefix)
		if err := h.store.RevokeClient(ctx, userID, clientID); err != nil {
			h.answerCallback(ctx, cb.ID, "Не удалось отозвать клиента")

			return
		}

		h.hub.Disconnect(clientID)
		h.answerCallback(ctx, cb.ID, "Клиент отозван")
		h.editClientsView(ctx, userID, chatID, msgID)
	default:
		h.answerCallback(ctx, cb.ID, "")
	}
}

func (h *Handler) sendSettingsMessage(ctx context.Context, userID, chatID int64) {
	text, markup, err := h.buildSettingsView(ctx, userID)
	if err != nil {
		h.logger.Error("build settings view failed", "err", err)
		h.sendText(ctx, chatID, "Не удалось загрузить настройки.")

		return
	}

	_, err = h.api.SendMessage(ctx, &tgbot.SendMessageParams{
		ChatID:      chatID,
		Text:        text,
		ReplyMarkup: markup,
	})
	if err != nil {
		h.logger.Error("send settings message failed", "err", err)
	}
}

func (h *Handler) editSettingsView(ctx context.Context, userID, chatID int64, msgID int) {
	text, markup, err := h.buildSettingsView(ctx, userID)
	if err != nil {
		h.logger.Error("build settings view failed", "err", err)

		return
	}

	h.editInlineMessage(ctx, chatID, msgID, text, markup)
}

func (h *Handler) editClientsView(ctx context.Context, userID, chatID int64, msgID int) {
	text, markup, err := h.buildClientsView(ctx, userID)
	if err != nil {
		h.logger.Error("build clients view failed", "err", err)

		return
	}

	h.editInlineMessage(ctx, chatID, msgID, text, markup)
}

func (h *Handler) editRevokeView(ctx context.Context, userID, chatID int64, msgID int) {
	text, markup, err := h.buildRevokeView(ctx, userID)
	if err != nil {
		h.logger.Error("build revoke view failed", "err", err)

		return
	}

	h.editInlineMessage(ctx, chatID, msgID, text, markup)
}

func (h *Handler) buildSettingsView(ctx context.Context, userID int64) (string, *models.InlineKeyboardMarkup, error) {
	settings, err := h.store.GetUserSettings(ctx, userID)
	if err != nil {
		return "", nil, err
	}

	clients, err := h.store.ListClients(ctx, userID)
	if err != nil {
		return "", nil, err
	}

	modelsList, err := h.store.ListModels(ctx, userID)
	if err != nil {
		return "", nil, err
	}

	promptsList, err := h.store.ListPrompts(ctx, userID)
	if err != nil {
		return "", nil, err
	}

	activeSummary := "не выбран"

	for _, c := range clients {
		if c.ID == settings.ActiveClientID {
			activeSummary = fmt.Sprintf("%s (%s)", c.Name, onlineLabel(h.hub.IsOnline(c.ID)))

			break
		}
	}

	activeModelSummary := "не выбрана"

	for _, m := range modelsList {
		if m.ID == settings.ActiveModelID {
			activeModelSummary = fmt.Sprintf("%s (%s)", m.DisplayName, m.ProviderName)

			break
		}
	}

	activePromptSummary := store.DefaultPromptName

	for _, pr := range promptsList {
		if pr.ID == settings.ActivePromptID {
			activePromptSummary = pr.Name

			break
		}
	}

	formatLabel := "Фото"
	if settings.SendAsDocument {
		formatLabel = "Файл (PNG)"
	}

	text := fmt.Sprintf(
		"Настройки\nАктивный клиент: %s\nФормат скриншота: %s\nОсновная модель: %s\nАктивный промпт: %s",
		activeSummary,
		formatLabel,
		activeModelSummary,
		activePromptSummary,
	)

	promptsCount := max(len(promptsList), 1)

	markup := &models.InlineKeyboardMarkup{
		InlineKeyboard: [][]models.InlineKeyboardButton{
			{
				{Text: fmt.Sprintf("Клиенты (%d)", len(clients)), CallbackData: cbClients},
				{Text: "Формат: " + formatLabel, CallbackData: cbToggleFormat},
			},
			{
				{Text: fmt.Sprintf("Модели (%d)", len(modelsList)), CallbackData: cbModels},
				{Text: fmt.Sprintf("Промпты (%d)", promptsCount), CallbackData: cbPrompts},
			},
			{
				{Text: "Обновить", CallbackData: cbSettings},
			},
		},
	}

	return text, markup, nil
}

func (h *Handler) buildClientsView(ctx context.Context, userID int64) (string, *models.InlineKeyboardMarkup, error) {
	settings, err := h.store.GetUserSettings(ctx, userID)
	if err != nil {
		return "", nil, err
	}

	clients, err := h.store.ListClients(ctx, userID)
	if err != nil {
		return "", nil, err
	}

	var rows [][]models.InlineKeyboardButton

	for _, c := range clients {
		prefix := ""
		if c.ID == settings.ActiveClientID {
			prefix = "[*] "
		}

		label := fmt.Sprintf("%s%s (%s)", prefix, c.Name, onlineLabel(h.hub.IsOnline(c.ID)))
		rows = append(rows, []models.InlineKeyboardButton{
			{Text: label, CallbackData: cbSelectPrefix + c.ID},
		})
	}

	actionRow := []models.InlineKeyboardButton{
		{Text: "Добавить клиент", CallbackData: cbAddClient},
	}

	if len(clients) > 0 {
		actionRow = append(actionRow, models.InlineKeyboardButton{
			Text:         "Отозвать",
			CallbackData: cbRevokeMenu,
		})
	}

	rows = append(rows, actionRow)
	rows = append(rows, []models.InlineKeyboardButton{
		{Text: "Назад", CallbackData: cbSettings},
	})

	text := "Клиенты (нажми на клиент, чтобы сделать его активным):"
	if len(clients) == 0 {
		text = "Клиенты пока не добавлены."
	}

	return text, &models.InlineKeyboardMarkup{InlineKeyboard: rows}, nil
}

func (h *Handler) buildRevokeView(ctx context.Context, userID int64) (string, *models.InlineKeyboardMarkup, error) {
	clients, err := h.store.ListClients(ctx, userID)
	if err != nil {
		return "", nil, err
	}

	var rows [][]models.InlineKeyboardButton

	for _, c := range clients {
		label := fmt.Sprintf("Отозвать %s (%s)", c.Name, onlineLabel(h.hub.IsOnline(c.ID)))
		rows = append(rows, []models.InlineKeyboardButton{
			{Text: label, CallbackData: cbRevokePrefix + c.ID},
		})
	}

	rows = append(rows, []models.InlineKeyboardButton{
		{Text: "Назад", CallbackData: cbClients},
	})

	text := "Выбери клиент для отзыва (соединение будет разорвано сразу):"
	if len(clients) == 0 {
		text = "Нет активных клиентов для отзыва."
	}

	return text, &models.InlineKeyboardMarkup{InlineKeyboard: rows}, nil
}

func (h *Handler) sendPairingInstructions(ctx context.Context, chatID int64, name, token string) {
	setupCmd := h.FormatSetupCommand(token)
	text := fmt.Sprintf(
		"Клиент <b>%s</b> создан.\nТокен показан один раз. Выполни на машине клиента:\n\n<pre><code>%s\npenguin-client start</code></pre>",
		html.EscapeString(name),
		html.EscapeString(setupCmd),
	)

	_, err := h.api.SendMessage(ctx, &tgbot.SendMessageParams{
		ChatID:    chatID,
		Text:      text,
		ParseMode: models.ParseModeHTML,
		ReplyMarkup: &models.InlineKeyboardMarkup{
			InlineKeyboard: [][]models.InlineKeyboardButton{
				{
					{Text: "Удалить это сообщение", CallbackData: cbDeleteMsg},
				},
			},
		},
	})
	if err != nil {
		h.logger.Error("send pairing instructions failed", "err", err)
	}
}

func (h *Handler) FormatSetupCommand(token string) string {
	parts := []string{
		"penguin-client setup",
		"--server", h.publicWSURL,
		"--token", token,
	}

	if h.certPin != "" {
		parts = append(parts, "--pin", h.certPin)
	}

	return strings.Join(parts, " ")
}

func (h *Handler) activeClientSummary(ctx context.Context, userID int64) string {
	settings, err := h.store.GetUserSettings(ctx, userID)
	if err != nil || settings.ActiveClientID == "" {
		return "Клиент не подключен. Открой Настройки -> Клиенты."
	}

	c, err := h.store.GetClient(ctx, userID, settings.ActiveClientID)
	if err != nil {
		return "Клиент не подключен. Открой Настройки -> Клиенты."
	}

	return fmt.Sprintf("Активный клиент: %s (%s)", c.Name, onlineLabel(h.hub.IsOnline(c.ID)))
}

func (h *Handler) nextClientName(ctx context.Context, userID int64) (string, error) {
	clients, err := h.store.ListClients(ctx, userID)
	if err != nil {
		return "", err
	}

	existing := make(map[string]struct{}, len(clients))
	for _, c := range clients {
		existing[c.Name] = struct{}{}
	}

	for i := 1; ; i++ {
		candidate := fmt.Sprintf("client-%d", i)
		if _, exists := existing[candidate]; !exists {
			return candidate, nil
		}
	}
}

func (h *Handler) editInlineMessage(ctx context.Context, chatID int64, msgID int, text string, markup *models.InlineKeyboardMarkup) {
	_, err := h.api.EditMessageText(ctx, &tgbot.EditMessageTextParams{
		ChatID:      chatID,
		MessageID:   msgID,
		Text:        text,
		ReplyMarkup: inlineReplyMarkup(markup),
	})
	if err != nil && !strings.Contains(err.Error(), "message is not modified") {
		h.logger.Warn("edit inline message failed", "err", err)
	}
}

func (h *Handler) answerCallback(ctx context.Context, callbackID, text string) {
	_, err := h.api.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: callbackID,
		Text:            text,
	})
	if err != nil {
		h.logger.Warn("answer callback query failed", "err", err)
	}
}

func (h *Handler) sendText(ctx context.Context, chatID int64, text string) {
	_, err := h.api.SendMessage(ctx, &tgbot.SendMessageParams{
		ChatID: chatID,
		Text:   text,
	})
	if err != nil {
		h.logger.Error("send text message failed", "err", err)
	}
}

func mainReplyKeyboard() *models.ReplyKeyboardMarkup {
	return &models.ReplyKeyboardMarkup{
		ResizeKeyboard: true,
		IsPersistent:   true,
		Keyboard: [][]models.KeyboardButton{
			{
				{Text: btnScreenshot},
				{Text: btnScreenshotAI},
				{Text: btnSettings},
			},
		},
	}
}

func callbackTarget(cb *models.CallbackQuery) (int64, int, bool) {
	if cb.Message.Message == nil {
		return 0, 0, false
	}

	return cb.Message.Message.Chat.ID, cb.Message.Message.ID, true
}

func onlineLabel(online bool) string {
	if online {
		return "онлайн"
	}

	return "офлайн"
}

func formatScreenshotError(clientName string, err error) string {
	switch {
	case errors.Is(err, hub.ErrClientOffline):
		return fmt.Sprintf("Клиент %s сейчас офлайн.", clientName)
	case errors.Is(err, hub.ErrClientDisconnected):
		return fmt.Sprintf("Клиент %s отключился во время снятия скриншота.", clientName)
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Sprintf("Таймаут ожидания скриншота от клиента %s.", clientName)
	default:
		return fmt.Sprintf("Ошибка снятия скриншота на %s: %v", clientName, err)
	}
}
