package bot

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/feytox/penguin-bot/internal/llm"
	"github.com/feytox/penguin-bot/internal/store"
)

const (
	btnScreenshotAI = "Скрин + AI"

	cbRegenSame   = "rg:"
	cbRegenPick   = "rgp:"
	cbRegenBack   = "rgb:"
	cbRegenModel  = "rgm:"
	maxGenCache   = 50
	defaultLLMTMO = 2 * time.Minute
)

type generation struct {
	ID         string
	OwnerTGID  int64
	ChatID     int64
	MessageID  int
	Image      llm.Image
	PromptText string
	ModelID    string
	ModelLabel string
	LastText   string
	Busy       bool
}

type genCache struct {
	mu      sync.Mutex
	maxSize int
	order   []string
	items   map[string]*generation
}

func newGenCache(maxSize int) *genCache {
	if maxSize <= 0 {
		maxSize = maxGenCache
	}

	return &genCache{
		maxSize: maxSize,
		items:   make(map[string]*generation, maxSize),
	}
}

func (c *genCache) put(g *generation) string {
	c.mu.Lock()
	defer c.mu.Unlock()

	if g.ID == "" {
		g.ID = newGenID()
	}

	if _, exists := c.items[g.ID]; !exists {
		c.order = append(c.order, g.ID)
	}

	c.items[g.ID] = g

	for len(c.order) > c.maxSize {
		oldest := c.order[0]
		c.order = c.order[1:]

		if entry, ok := c.items[oldest]; ok && !entry.Busy {
			delete(c.items, oldest)
		}
	}

	return g.ID
}

func (c *genCache) peek(ownerTGID int64, genID string) (generation, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	g, ok := c.items[genID]
	if !ok || g.OwnerTGID != ownerTGID {
		return generation{}, false
	}

	return *g, true
}

func (c *genCache) acquire(ownerTGID int64, genID string) (generation, bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	g, ok := c.items[genID]
	if !ok || g.OwnerTGID != ownerTGID {
		return generation{}, false, false
	}

	if g.Busy {
		return *g, true, true
	}

	g.Busy = true

	return *g, true, false
}

func (c *genCache) finish(genID, modelID, modelLabel, lastText string, updated bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	g, ok := c.items[genID]
	if !ok {
		return
	}

	if updated {
		g.ModelID = modelID
		g.ModelLabel = modelLabel
		g.LastText = lastText
	}

	g.Busy = false
}

func newGenID() string {
	var buf [8]byte

	_, _ = rand.Read(buf[:])

	return hex.EncodeToString(buf[:])
}

func (h *Handler) handleScreenshotAI(ctx context.Context, userID, chatID int64) {
	if h.llmReg == nil {
		h.sendText(ctx, chatID, "LLM не настроен на сервере.")

		return
	}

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
		h.sendText(ctx, chatID, "Активный клиент не найден. Выбери клиент в Настройках.")

		return
	}

	if !h.hub.IsOnline(clientInfo.ID) {
		h.sendText(ctx, chatID, fmt.Sprintf("Клиент %s сейчас офлайн.", clientInfo.Name))

		return
	}

	if settings.ActiveModelID == "" {
		h.sendText(ctx, chatID, "Модель не настроена. Открой Настройки -> Модели -> + Провайдер.")

		return
	}

	modelInfo, err := h.store.GetModel(ctx, userID, settings.ActiveModelID)
	if err != nil {
		h.sendText(ctx, chatID, "Основная модель не найдена. Выбери модель в Настройках -> Модели.")

		return
	}

	prompt, err := h.store.EnsureDefaultPrompt(ctx, userID)
	if err != nil {
		h.logger.Error("ensure default prompt failed", "user_id", userID, "err", err)
		h.sendText(ctx, chatID, "Не удалось загрузить промпт.")

		return
	}

	statusMsg, err := h.api.SendMessage(ctx, &tgbot.SendMessageParams{
		ChatID: chatID,
		Text:   "Снимаю скриншот...",
	})
	if err != nil {
		h.logger.Error("send ai status message failed", "err", err)

		return
	}

	_, _ = h.api.SendChatAction(ctx, &tgbot.SendChatActionParams{
		ChatID: chatID,
		Action: models.ChatActionTyping,
	})

	reqCtx, cancelShot := context.WithTimeout(ctx, h.screenshotTimeout)
	imgBytes, err := h.hub.RequestScreenshot(reqCtx, clientInfo.ID)

	cancelShot()

	if err != nil {
		h.logger.Warn("screenshot request for ai failed", "client_id", clientInfo.ID, "err", err)
		h.editPlainMessage(ctx, chatID, statusMsg.ID, formatScreenshotError(clientInfo.Name, err), nil)

		return
	}

	prepared, err := llm.PrepareImage(imgBytes)
	if err != nil {
		h.logger.Error("prepare image failed", "err", err)
		h.editPlainMessage(ctx, chatID, statusMsg.ID, "Не удалось обработать скриншот для отправки в модель.", nil)

		return
	}

	h.editPlainMessage(ctx, chatID, statusMsg.ID, fmt.Sprintf("Думаю (%s)...", modelInfo.DisplayName), nil)

	answerText, err := h.callModelWithImage(ctx, userID, modelInfo.ID, prompt.Body, prepared)

	genID := h.gens.put(&generation{
		OwnerTGID:  userID,
		ChatID:     chatID,
		MessageID:  statusMsg.ID,
		Image:      prepared,
		PromptText: prompt.Body,
		ModelID:    modelInfo.ID,
		ModelLabel: modelInfo.DisplayName,
		LastText:   answerText,
	})

	markup := h.buildRegenKeyboard(ctx, userID, genID)

	if err != nil {
		h.logger.Warn("llm completion failed", "model_id", modelInfo.ID, "err", err)
		h.editPlainMessage(ctx, chatID, statusMsg.ID, fmt.Sprintf("Ошибка (%s): %s", modelInfo.DisplayName, describeLLMError(err)), markup)

		return
	}

	h.editAIResponseMessage(ctx, chatID, statusMsg.ID, modelInfo.DisplayName, answerText, "", markup)
}

func (h *Handler) handleRegenCallback(ctx context.Context, cb *models.CallbackQuery, userID, chatID int64, msgID int, data string) bool {
	switch {
	case strings.HasPrefix(data, cbRegenSame):
		genID := strings.TrimPrefix(data, cbRegenSame)
		h.regenerateMessage(ctx, cb, userID, chatID, msgID, genID, "")
	case strings.HasPrefix(data, cbRegenPick):
		genID := strings.TrimPrefix(data, cbRegenPick)
		h.openRegenModelPicker(ctx, cb, userID, chatID, msgID, genID)
	case strings.HasPrefix(data, cbRegenBack):
		genID := strings.TrimPrefix(data, cbRegenBack)
		h.closeRegenModelPicker(ctx, cb, userID, chatID, msgID, genID)
	case strings.HasPrefix(data, cbRegenModel):
		rest := strings.TrimPrefix(data, cbRegenModel)

		genID, modelID, ok := strings.Cut(rest, ":")
		if !ok {
			h.answerCallback(ctx, cb.ID, "Некорректная кнопка")

			return true
		}

		h.regenerateMessage(ctx, cb, userID, chatID, msgID, genID, modelID)
	default:
		return false
	}

	return true
}

func (h *Handler) openRegenModelPicker(ctx context.Context, cb *models.CallbackQuery, userID, chatID int64, msgID int, genID string) {
	gen, ok := h.gens.peek(userID, genID)
	if !ok {
		h.answerCallback(ctx, cb.ID, "Скриншот для перегенерации устарел")
		h.clearReplyMarkup(ctx, chatID, msgID)

		return
	}

	if gen.Busy {
		h.answerCallback(ctx, cb.ID, "Уже генерирую...")

		return
	}

	modelsList, err := h.store.ListModels(ctx, userID)
	if err != nil || len(modelsList) == 0 {
		h.answerCallback(ctx, cb.ID, "Нет доступных моделей")

		return
	}

	var rows [][]models.InlineKeyboardButton

	for _, m := range modelsList {
		prefix := ""
		if m.ID == gen.ModelID {
			prefix = "[*] "
		}

		label := fmt.Sprintf("%s%s (%s)", prefix, m.DisplayName, m.ProviderName)
		rows = append(rows, []models.InlineKeyboardButton{
			{Text: label, CallbackData: cbRegenModel + genID + ":" + m.ID},
		})
	}

	rows = append(rows, []models.InlineKeyboardButton{
		{Text: "Назад", CallbackData: cbRegenBack + genID},
	})

	h.answerCallback(ctx, cb.ID, "")
	_, _ = h.api.EditMessageReplyMarkup(ctx, &tgbot.EditMessageReplyMarkupParams{
		ChatID:      chatID,
		MessageID:   msgID,
		ReplyMarkup: &models.InlineKeyboardMarkup{InlineKeyboard: rows},
	})
}

func (h *Handler) closeRegenModelPicker(ctx context.Context, cb *models.CallbackQuery, userID, chatID int64, msgID int, genID string) {
	gen, ok := h.gens.peek(userID, genID)
	if !ok {
		h.answerCallback(ctx, cb.ID, "Скриншот для перегенерации устарел")
		h.clearReplyMarkup(ctx, chatID, msgID)

		return
	}

	if gen.Busy {
		h.answerCallback(ctx, cb.ID, "Уже генерирую...")

		return
	}

	h.answerCallback(ctx, cb.ID, "")
	_, _ = h.api.EditMessageReplyMarkup(ctx, &tgbot.EditMessageReplyMarkupParams{
		ChatID:      chatID,
		MessageID:   msgID,
		ReplyMarkup: h.buildRegenKeyboard(ctx, userID, genID),
	})
}

func (h *Handler) regenerateMessage(ctx context.Context, cb *models.CallbackQuery, userID, chatID int64, msgID int, genID, overrideModelID string) {
	if h.llmReg == nil {
		h.answerCallback(ctx, cb.ID, "LLM не настроен")

		return
	}

	gen, ok, busy := h.gens.acquire(userID, genID)
	if !ok {
		h.answerCallback(ctx, cb.ID, "Скриншот для перегенерации устарел")
		h.clearReplyMarkup(ctx, chatID, msgID)

		return
	}

	if busy {
		h.answerCallback(ctx, cb.ID, "Уже генерирую...")

		return
	}

	targetModelID := gen.ModelID
	if overrideModelID != "" {
		targetModelID = overrideModelID
	}

	targetModel, err := h.store.GetModel(ctx, userID, targetModelID)
	if err != nil {
		h.gens.finish(genID, "", "", "", false)
		h.answerCallback(ctx, cb.ID, "Модель удалена или не найдена")

		markup := h.buildRegenKeyboard(ctx, userID, genID)
		h.restoreGenerationAfterError(ctx, chatID, msgID, gen, "Выбранная модель больше не существует.", markup)

		return
	}

	h.answerCallback(ctx, cb.ID, "Генерирую...")
	h.editPlainMessage(ctx, chatID, msgID, fmt.Sprintf("Генерирую (%s)...", targetModel.DisplayName), nil)

	answerText, err := h.callModelWithImage(ctx, userID, targetModel.ID, gen.PromptText, gen.Image)
	if err != nil {
		h.gens.finish(genID, "", "", "", false)
		h.logger.Warn("llm regeneration failed", "model_id", targetModel.ID, "err", err)

		note := fmt.Sprintf("Ошибка (%s): %s", targetModel.DisplayName, describeLLMError(err))
		markup := h.buildRegenKeyboard(ctx, userID, genID)
		h.restoreGenerationAfterError(ctx, chatID, msgID, gen, note, markup)

		return
	}

	h.gens.finish(genID, targetModel.ID, targetModel.DisplayName, answerText, true)
	markup := h.buildRegenKeyboard(ctx, userID, genID)
	h.editAIResponseMessage(ctx, chatID, msgID, targetModel.DisplayName, answerText, "", markup)
}

func (h *Handler) restoreGenerationAfterError(ctx context.Context, chatID int64, msgID int, gen generation, note string, markup *models.InlineKeyboardMarkup) {
	if strings.TrimSpace(gen.LastText) == "" {
		h.editPlainMessage(ctx, chatID, msgID, note, markup)

		return
	}

	h.editAIResponseMessage(ctx, chatID, msgID, gen.ModelLabel, gen.LastText, note, markup)
}

func (h *Handler) callModelWithImage(ctx context.Context, userID int64, modelID, promptText string, img llm.Image) (string, error) {
	modelInfo, providerInfo, err := h.store.GetModelWithProvider(ctx, userID, modelID)
	if err != nil {
		return "", err
	}

	client, err := h.llmReg.Client(ctx, toRegistryProvider(providerInfo))
	if err != nil {
		return "", err
	}

	reqCtx, cancel := context.WithTimeout(ctx, h.llmTimeout)
	defer cancel()

	resp, err := client.Complete(reqCtx, llm.Request{
		Model:       modelInfo.Name,
		System:      promptText,
		Temperature: modelInfo.Temperature,
		MaxTokens:   modelInfo.MaxTokens,
		Messages: []llm.Message{
			{
				Role:   llm.RoleUser,
				Images: []llm.Image{img},
			},
		},
	})
	if err != nil {
		return "", err
	}

	return resp.Text, nil
}

func (h *Handler) buildRegenKeyboard(ctx context.Context, userID int64, genID string) *models.InlineKeyboardMarkup {
	row := []models.InlineKeyboardButton{
		{Text: "Повторить", CallbackData: cbRegenSame + genID},
	}

	modelsList, err := h.store.ListModels(ctx, userID)
	if err == nil && len(modelsList) > 1 {
		row = append(row, models.InlineKeyboardButton{
			Text:         "Другая модель",
			CallbackData: cbRegenPick + genID,
		})
	}

	return &models.InlineKeyboardMarkup{
		InlineKeyboard: [][]models.InlineKeyboardButton{row},
	}
}

func (h *Handler) editAIResponseMessage(ctx context.Context, chatID int64, msgID int, modelLabel, body, note string, markup *models.InlineKeyboardMarkup) {
	htmlText := formatAIResponseHTML(modelLabel, body, note)

	_, err := h.api.EditMessageText(ctx, &tgbot.EditMessageTextParams{
		ChatID:      chatID,
		MessageID:   msgID,
		Text:        htmlText,
		ParseMode:   models.ParseModeHTML,
		ReplyMarkup: inlineReplyMarkup(markup),
	})
	if err == nil || strings.Contains(err.Error(), "message is not modified") {
		return
	}

	h.logger.Warn("edit ai html message failed, falling back to plain", "err", err)
	h.editPlainMessage(ctx, chatID, msgID, formatAIResponsePlain(modelLabel, body, note), markup)
}

func (h *Handler) editPlainMessage(ctx context.Context, chatID int64, msgID int, text string, markup *models.InlineKeyboardMarkup) {
	_, err := h.api.EditMessageText(ctx, &tgbot.EditMessageTextParams{
		ChatID:      chatID,
		MessageID:   msgID,
		Text:        text,
		ReplyMarkup: inlineReplyMarkup(markup),
	})
	if err != nil && !strings.Contains(err.Error(), "message is not modified") {
		h.logger.Warn("edit plain message failed", "err", err)
	}
}

func inlineReplyMarkup(markup *models.InlineKeyboardMarkup) models.ReplyMarkup {
	if markup == nil {
		return nil
	}

	return markup
}

func (h *Handler) clearReplyMarkup(ctx context.Context, chatID int64, msgID int) {
	_, _ = h.api.EditMessageReplyMarkup(ctx, &tgbot.EditMessageReplyMarkupParams{
		ChatID:      chatID,
		MessageID:   msgID,
		ReplyMarkup: &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{}},
	})
}

func describeLLMError(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "превышено время ожидания ответа."
	}

	if errors.Is(err, store.ErrNoMasterKey) {
		return "не настроен MASTER_KEY на сервере."
	}

	if perr, ok := errors.AsType[*llm.Error](err); ok {
		switch perr.Status {
		case 0:
			return fmt.Sprintf("не удалось подключиться к %s.", perr.Provider)
		case http.StatusUnauthorized, http.StatusForbidden:
			return fmt.Sprintf("%s отклонил API-ключ (HTTP %d).", perr.Provider, perr.Status)
		case http.StatusNotFound:
			return perr.Provider + " не нашел модель (HTTP 404)."
		case http.StatusTooManyRequests:
			return perr.Provider + " ограничил частоту запросов (HTTP 429)."
		default:
			if perr.Message != "" {
				return fmt.Sprintf("%s (HTTP %d): %s", perr.Provider, perr.Status, truncateRunes(perr.Message, 200))
			}

			return fmt.Sprintf("%s вернул ошибку HTTP %d.", perr.Provider, perr.Status)
		}
	}

	return truncateRunes(err.Error(), 200)
}
