package bot

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/feytox/penguin-bot/internal/llm"
	"github.com/feytox/penguin-bot/internal/llm/registry"
	"github.com/feytox/penguin-bot/internal/store"
)

const (
	cbModels        = "models"
	cbProviders     = "providers"
	cbProviderNew   = "prv_new"
	cbProviderAdd   = "prv_add:"
	cbProvider      = "prv:"
	cbProviderEdit  = "prv_ed:"
	cbProviderDel   = "prv_del:"
	cbProviderDrop  = "prv_drop:"
	cbModelNew      = "mdl_new:"
	cbModel         = "mdl:"
	cbModelSet      = "mdl_set:"
	cbModelEdit     = "mdl_ed:"
	cbModelTest     = "mdl_tst:"
	cbModelDel      = "mdl_del:"
	cbModelDrop     = "mdl_drop:"
	cbPrompts       = "prompts"
	cbPromptNew     = "prm_new"
	cbPrompt        = "prm:"
	cbPromptSet     = "prm_set:"
	cbPromptEdit    = "prm_ed:"
	cbPromptDel     = "prm_del:"
	cbPromptDrop    = "prm_drop:"
	testReplyMaxLen = 600
)

type providerKindMeta struct {
	kind       registry.ProviderKind
	label      string
	defaultURL string
	exampleID  string
}

var providerKinds = []providerKindMeta{
	{
		kind:       registry.ProviderOpenRouter,
		label:      "OpenRouter",
		defaultURL: "https://openrouter.ai/api/v1",
		exampleID:  "google/gemini-2.5-flash",
	},
	{
		kind:       registry.ProviderGemini,
		label:      "Gemini API",
		defaultURL: "https://generativelanguage.googleapis.com",
		exampleID:  "gemini-2.5-flash",
	},
	{
		kind:       registry.ProviderOpenAI,
		label:      "OpenAI-совместимый",
		defaultURL: "https://api.openai.com/v1",
		exampleID:  "gpt-4.1-mini",
	},
}

func lookupProviderMeta(kind string) providerKindMeta {
	for _, m := range providerKinds {
		if string(m.kind) == kind {
			return m
		}
	}

	return providerKindMeta{
		kind:  registry.ProviderKind(kind),
		label: kind,
	}
}

func (h *Handler) handleLLMSettingsCallback(ctx context.Context, cb *models.CallbackQuery, userID, chatID int64, msgID int, data string) bool {
	switch {
	case data == cbModels:
		h.answerCallback(ctx, cb.ID, "")
		h.editHTMLView(ctx, chatID, msgID, func() (string, *models.InlineKeyboardMarkup, error) {
			return h.buildModelsView(ctx, userID)
		})
	case data == cbProviders:
		h.answerCallback(ctx, cb.ID, "")
		h.editHTMLView(ctx, chatID, msgID, func() (string, *models.InlineKeyboardMarkup, error) {
			return h.buildProvidersView(ctx, userID)
		})
	case data == cbProviderNew:
		h.answerCallback(ctx, cb.ID, "")

		text, markup := buildProviderKindsView()
		h.editInlineHTML(ctx, chatID, msgID, text, markup)
	case strings.HasPrefix(data, cbProviderAdd):
		kind := strings.TrimPrefix(data, cbProviderAdd)
		if !registry.ProviderKind(kind).Valid() {
			h.answerCallback(ctx, cb.ID, "Неизвестный тип провайдера")

			return true
		}

		h.answerCallback(ctx, cb.ID, "")
		h.startDialog(ctx, userID, chatID, h.newProviderDialog(userID, kind))
	case strings.HasPrefix(data, cbProvider):
		providerID := strings.TrimPrefix(data, cbProvider)

		h.answerCallback(ctx, cb.ID, "")
		h.editHTMLView(ctx, chatID, msgID, func() (string, *models.InlineKeyboardMarkup, error) {
			return h.buildProviderView(ctx, userID, providerID)
		})
	case strings.HasPrefix(data, cbProviderEdit):
		rest := strings.TrimPrefix(data, cbProviderEdit)

		providerID, field, ok := strings.Cut(rest, ":")
		if !ok {
			h.answerCallback(ctx, cb.ID, "Некорректная кнопка")

			return true
		}

		d, err := h.editProviderDialog(ctx, userID, providerID, field)
		if err != nil {
			h.answerCallback(ctx, cb.ID, "Провайдер не найден")

			return true
		}

		h.answerCallback(ctx, cb.ID, "")
		h.startDialog(ctx, userID, chatID, d)
	case strings.HasPrefix(data, cbProviderDel):
		providerID := strings.TrimPrefix(data, cbProviderDel)

		h.answerCallback(ctx, cb.ID, "")
		h.editHTMLView(ctx, chatID, msgID, func() (string, *models.InlineKeyboardMarkup, error) {
			return h.buildDeleteProviderConfirmView(ctx, userID, providerID)
		})
	case strings.HasPrefix(data, cbProviderDrop):
		providerID := strings.TrimPrefix(data, cbProviderDrop)
		if err := h.store.DeleteProvider(ctx, userID, providerID); err != nil {
			h.answerCallback(ctx, cb.ID, "Не удалось удалить провайдера")

			return true
		}

		if h.llmReg != nil {
			h.llmReg.Invalidate(providerID)
		}

		h.answerCallback(ctx, cb.ID, "Провайдер удален")
		h.editHTMLView(ctx, chatID, msgID, func() (string, *models.InlineKeyboardMarkup, error) {
			return h.buildProvidersView(ctx, userID)
		})
	case strings.HasPrefix(data, cbModelNew):
		providerID := strings.TrimPrefix(data, cbModelNew)

		d, err := h.newModelDialog(ctx, userID, providerID)
		if err != nil {
			h.answerCallback(ctx, cb.ID, "Провайдер не найден")

			return true
		}

		h.answerCallback(ctx, cb.ID, "")
		h.startDialog(ctx, userID, chatID, d)
	case strings.HasPrefix(data, cbModel):
		modelID := strings.TrimPrefix(data, cbModel)

		h.answerCallback(ctx, cb.ID, "")
		h.editHTMLView(ctx, chatID, msgID, func() (string, *models.InlineKeyboardMarkup, error) {
			return h.buildModelView(ctx, userID, modelID, "")
		})
	case strings.HasPrefix(data, cbModelSet):
		modelID := strings.TrimPrefix(data, cbModelSet)
		if err := h.store.SetActiveModel(ctx, userID, modelID); err != nil {
			h.answerCallback(ctx, cb.ID, "Модель не найдена")

			return true
		}

		h.answerCallback(ctx, cb.ID, "Основная модель обновлена")
		h.editHTMLView(ctx, chatID, msgID, func() (string, *models.InlineKeyboardMarkup, error) {
			return h.buildModelView(ctx, userID, modelID, "")
		})
	case strings.HasPrefix(data, cbModelEdit):
		rest := strings.TrimPrefix(data, cbModelEdit)

		modelID, field, ok := strings.Cut(rest, ":")
		if !ok {
			h.answerCallback(ctx, cb.ID, "Некорректная кнопка")

			return true
		}

		d, err := h.editModelDialog(ctx, userID, modelID, field)
		if err != nil {
			h.answerCallback(ctx, cb.ID, "Модель не найдена")

			return true
		}

		h.answerCallback(ctx, cb.ID, "")
		h.startDialog(ctx, userID, chatID, d)
	case strings.HasPrefix(data, cbModelTest):
		modelID := strings.TrimPrefix(data, cbModelTest)

		h.answerCallback(ctx, cb.ID, "Проверяю модель...")
		note := h.runModelTest(ctx, userID, modelID)
		h.editHTMLView(ctx, chatID, msgID, func() (string, *models.InlineKeyboardMarkup, error) {
			return h.buildModelView(ctx, userID, modelID, note)
		})
	case strings.HasPrefix(data, cbModelDel):
		modelID := strings.TrimPrefix(data, cbModelDel)

		h.answerCallback(ctx, cb.ID, "")
		h.editHTMLView(ctx, chatID, msgID, func() (string, *models.InlineKeyboardMarkup, error) {
			return h.buildDeleteModelConfirmView(ctx, userID, modelID)
		})
	case strings.HasPrefix(data, cbModelDrop):
		modelID := strings.TrimPrefix(data, cbModelDrop)
		if err := h.store.DeleteModel(ctx, userID, modelID); err != nil {
			h.answerCallback(ctx, cb.ID, "Не удалось удалить модель")

			return true
		}

		h.answerCallback(ctx, cb.ID, "Модель удалена")
		h.editHTMLView(ctx, chatID, msgID, func() (string, *models.InlineKeyboardMarkup, error) {
			return h.buildModelsView(ctx, userID)
		})
	case data == cbPrompts:
		h.answerCallback(ctx, cb.ID, "")
		h.editHTMLView(ctx, chatID, msgID, func() (string, *models.InlineKeyboardMarkup, error) {
			return h.buildPromptsView(ctx, userID)
		})
	case data == cbPromptNew:
		h.answerCallback(ctx, cb.ID, "")
		h.startDialog(ctx, userID, chatID, h.newPromptDialog(userID))
	case strings.HasPrefix(data, cbPrompt):
		promptID := strings.TrimPrefix(data, cbPrompt)

		h.answerCallback(ctx, cb.ID, "")
		h.editHTMLView(ctx, chatID, msgID, func() (string, *models.InlineKeyboardMarkup, error) {
			return h.buildPromptView(ctx, userID, promptID)
		})
	case strings.HasPrefix(data, cbPromptSet):
		promptID := strings.TrimPrefix(data, cbPromptSet)
		if err := h.store.SetActivePrompt(ctx, userID, promptID); err != nil {
			h.answerCallback(ctx, cb.ID, "Промпт не найден")

			return true
		}

		h.answerCallback(ctx, cb.ID, "Активный промпт обновлен")
		h.editHTMLView(ctx, chatID, msgID, func() (string, *models.InlineKeyboardMarkup, error) {
			return h.buildPromptView(ctx, userID, promptID)
		})
	case strings.HasPrefix(data, cbPromptEdit):
		rest := strings.TrimPrefix(data, cbPromptEdit)

		promptID, field, ok := strings.Cut(rest, ":")
		if !ok {
			h.answerCallback(ctx, cb.ID, "Некорректная кнопка")

			return true
		}

		d, err := h.editPromptDialog(ctx, userID, promptID, field)
		if err != nil {
			h.answerCallback(ctx, cb.ID, "Промпт не найден")

			return true
		}

		h.answerCallback(ctx, cb.ID, "")
		h.startDialog(ctx, userID, chatID, d)
	case strings.HasPrefix(data, cbPromptDel):
		promptID := strings.TrimPrefix(data, cbPromptDel)

		h.answerCallback(ctx, cb.ID, "")
		h.editHTMLView(ctx, chatID, msgID, func() (string, *models.InlineKeyboardMarkup, error) {
			return h.buildDeletePromptConfirmView(ctx, userID, promptID)
		})
	case strings.HasPrefix(data, cbPromptDrop):
		promptID := strings.TrimPrefix(data, cbPromptDrop)
		if err := h.store.DeletePrompt(ctx, userID, promptID); err != nil {
			h.answerCallback(ctx, cb.ID, "Не удалось удалить промпт")

			return true
		}

		h.answerCallback(ctx, cb.ID, "Промпт удален")
		h.editHTMLView(ctx, chatID, msgID, func() (string, *models.InlineKeyboardMarkup, error) {
			return h.buildPromptsView(ctx, userID)
		})
	default:
		return false
	}

	return true
}

func (h *Handler) buildModelsView(ctx context.Context, userID int64) (string, *models.InlineKeyboardMarkup, error) {
	settings, err := h.store.GetUserSettings(ctx, userID)
	if err != nil {
		return "", nil, err
	}

	modelsList, err := h.store.ListModels(ctx, userID)
	if err != nil {
		return "", nil, err
	}

	providers, err := h.store.ListProviders(ctx, userID)
	if err != nil {
		return "", nil, err
	}

	var sb strings.Builder
	sb.WriteString("<b>Модели</b>\n\n")

	if len(modelsList) == 0 {
		sb.WriteString("Моделей пока нет. Подключи провайдера (OpenRouter, Gemini или OpenAI-совместимый API) и добавь модель.")
	} else {
		sb.WriteString("Основная модель отмечена [*]. Нажми на модель для настройки или смены основной:")
	}

	var rows [][]models.InlineKeyboardButton

	for _, m := range modelsList {
		prefix := ""
		if m.ID == settings.ActiveModelID {
			prefix = "[*] "
		}

		label := fmt.Sprintf("%s%s (%s)", prefix, m.DisplayName, m.ProviderName)
		rows = append(rows, []models.InlineKeyboardButton{
			{Text: label, CallbackData: cbModel + m.ID},
		})
	}

	rows = append(rows, []models.InlineKeyboardButton{
		{Text: fmt.Sprintf("Провайдеры (%d)", len(providers)), CallbackData: cbProviders},
		{Text: "+ Провайдер", CallbackData: cbProviderNew},
	})
	rows = append(rows, []models.InlineKeyboardButton{
		{Text: "Назад", CallbackData: cbSettings},
	})

	return sb.String(), &models.InlineKeyboardMarkup{InlineKeyboard: rows}, nil
}

func (h *Handler) buildProvidersView(ctx context.Context, userID int64) (string, *models.InlineKeyboardMarkup, error) {
	providers, err := h.store.ListProviders(ctx, userID)
	if err != nil {
		return "", nil, err
	}

	modelsList, err := h.store.ListModels(ctx, userID)
	if err != nil {
		return "", nil, err
	}

	countByProvider := make(map[string]int, len(providers))
	for _, m := range modelsList {
		countByProvider[m.ProviderID]++
	}

	var sb strings.Builder
	sb.WriteString("<b>Провайдеры</b>\n\n")

	if len(providers) == 0 {
		sb.WriteString("Провайдеры не подключены. Ключи хранятся в зашифрованном виде.")
	} else {
		sb.WriteString("Выбери провайдера, чтобы добавить модели или изменить настройки:")
	}

	var rows [][]models.InlineKeyboardButton

	for _, p := range providers {
		meta := lookupProviderMeta(p.Kind)
		label := fmt.Sprintf("%s (%s, %d мод.)", p.Name, meta.label, countByProvider[p.ID])
		rows = append(rows, []models.InlineKeyboardButton{
			{Text: label, CallbackData: cbProvider + p.ID},
		})
	}

	rows = append(rows, []models.InlineKeyboardButton{
		{Text: "+ Подключить провайдера", CallbackData: cbProviderNew},
	})
	rows = append(rows, []models.InlineKeyboardButton{
		{Text: "Назад", CallbackData: cbModels},
	})

	return sb.String(), &models.InlineKeyboardMarkup{InlineKeyboard: rows}, nil
}

func buildProviderKindsView() (string, *models.InlineKeyboardMarkup) {
	var rows [][]models.InlineKeyboardButton

	for _, meta := range providerKinds {
		rows = append(rows, []models.InlineKeyboardButton{
			{Text: meta.label, CallbackData: cbProviderAdd + string(meta.kind)},
		})
	}

	rows = append(rows, []models.InlineKeyboardButton{
		{Text: "Назад", CallbackData: cbProviders},
	})

	return "<b>Новый провайдер</b>\n\nВыбери тип API:", &models.InlineKeyboardMarkup{InlineKeyboard: rows}
}

func (h *Handler) buildProviderView(ctx context.Context, userID int64, providerID string) (string, *models.InlineKeyboardMarkup, error) {
	providers, err := h.store.ListProviders(ctx, userID)
	if err != nil {
		return "", nil, err
	}

	var (
		p     store.Provider
		found bool
	)

	for _, item := range providers {
		if item.ID == providerID {
			p = item
			found = true

			break
		}
	}

	if !found {
		return "", nil, store.ErrNotFound
	}

	modelsList, err := h.store.ListModelsByProvider(ctx, userID, providerID)
	if err != nil {
		return "", nil, err
	}

	meta := lookupProviderMeta(p.Kind)

	var sb strings.Builder
	sb.WriteString("<b>")
	sb.WriteString(html.EscapeString(p.Name))
	sb.WriteString("</b>\n\n")
	sb.WriteString("Тип: ")
	sb.WriteString(html.EscapeString(meta.label))
	sb.WriteByte('\n')

	if p.BaseURL == "" {
		sb.WriteString("Адрес API: стандартный (")
		sb.WriteString(html.EscapeString(meta.defaultURL))
		sb.WriteString(")\n")
	} else {
		sb.WriteString("Адрес API: <code>")
		sb.WriteString(html.EscapeString(p.BaseURL))
		sb.WriteString("</code>\n")
	}

	sb.WriteString("Ключ: ")
	sb.WriteString(formatKeyHint(p.KeyHint))

	if len(modelsList) == 0 {
		sb.WriteString("\n\nМоделей пока нет.")
	}

	var rows [][]models.InlineKeyboardButton

	for _, m := range modelsList {
		rows = append(rows, []models.InlineKeyboardButton{
			{Text: m.DisplayName, CallbackData: cbModel + m.ID},
		})
	}

	rows = append(rows,
		[]models.InlineKeyboardButton{
			{Text: "+ Добавить модель", CallbackData: cbModelNew + p.ID},
		},
		[]models.InlineKeyboardButton{
			{Text: "Название", CallbackData: cbProviderEdit + p.ID + ":name"},
			{Text: "Адрес API", CallbackData: cbProviderEdit + p.ID + ":url"},
			{Text: "Ключ", CallbackData: cbProviderEdit + p.ID + ":key"},
		},
		[]models.InlineKeyboardButton{
			{Text: "Удалить провайдера", CallbackData: cbProviderDel + p.ID},
		},
		[]models.InlineKeyboardButton{
			{Text: "Назад", CallbackData: cbProviders},
		},
	)

	return sb.String(), &models.InlineKeyboardMarkup{InlineKeyboard: rows}, nil
}

func (h *Handler) buildDeleteProviderConfirmView(ctx context.Context, userID int64, providerID string) (string, *models.InlineKeyboardMarkup, error) {
	providers, err := h.store.ListProviders(ctx, userID)
	if err != nil {
		return "", nil, err
	}

	var p store.Provider

	found := false

	for _, item := range providers {
		if item.ID == providerID {
			p = item
			found = true

			break
		}
	}

	if !found {
		return "", nil, store.ErrNotFound
	}

	text := fmt.Sprintf("Удалить провайдера <b>%s</b> вместе со всеми его моделями?", html.EscapeString(p.Name))
	markup := &models.InlineKeyboardMarkup{
		InlineKeyboard: [][]models.InlineKeyboardButton{
			{
				{Text: "Да, удалить", CallbackData: cbProviderDrop + providerID},
				{Text: "Отмена", CallbackData: cbProvider + providerID},
			},
		},
	}

	return text, markup, nil
}

func (h *Handler) buildModelView(ctx context.Context, userID int64, modelID, note string) (string, *models.InlineKeyboardMarkup, error) {
	m, err := h.store.GetModel(ctx, userID, modelID)
	if err != nil {
		return "", nil, err
	}

	settings, err := h.store.GetUserSettings(ctx, userID)
	if err != nil {
		return "", nil, err
	}

	isPrimary := settings.ActiveModelID == m.ID

	var sb strings.Builder
	sb.WriteString("<b>")
	sb.WriteString(html.EscapeString(m.DisplayName))
	sb.WriteString("</b>\n\n")
	sb.WriteString("ID модели: <code>")
	sb.WriteString(html.EscapeString(m.Name))
	sb.WriteString("</code>\n")
	sb.WriteString("Провайдер: ")
	sb.WriteString(html.EscapeString(m.ProviderName))
	sb.WriteByte('\n')

	if m.Temperature != nil {
		sb.WriteString("Temperature: ")
		sb.WriteString(strconv.FormatFloat(*m.Temperature, 'f', -1, 64))
		sb.WriteByte('\n')
	} else {
		sb.WriteString("Temperature: по умолчанию\n")
	}

	if m.MaxTokens > 0 {
		sb.WriteString("Лимит токенов: ")
		sb.WriteString(strconv.FormatInt(m.MaxTokens, 10))
		sb.WriteByte('\n')
	} else {
		sb.WriteString("Лимит токенов: нет\n")
	}

	if isPrimary {
		sb.WriteString("Статус: основная модель")
	} else {
		sb.WriteString("Статус: дополнительная (доступна для перегенерации)")
	}

	if note != "" {
		sb.WriteString("\n\n")
		sb.WriteString(note)
	}

	var rows [][]models.InlineKeyboardButton

	topRow := []models.InlineKeyboardButton{
		{Text: "Проверить", CallbackData: cbModelTest + m.ID},
	}

	if !isPrimary {
		topRow = append([]models.InlineKeyboardButton{
			{Text: "Сделать основной", CallbackData: cbModelSet + m.ID},
		}, topRow...)
	}

	rows = append(rows,
		topRow,
		[]models.InlineKeyboardButton{
			{Text: "Название", CallbackData: cbModelEdit + m.ID + ":display"},
			{Text: "ID модели", CallbackData: cbModelEdit + m.ID + ":name"},
		},
		[]models.InlineKeyboardButton{
			{Text: "Temperature", CallbackData: cbModelEdit + m.ID + ":temp"},
			{Text: "Лимит токенов", CallbackData: cbModelEdit + m.ID + ":tokens"},
		},
		[]models.InlineKeyboardButton{
			{Text: "Удалить модель", CallbackData: cbModelDel + m.ID},
		},
		[]models.InlineKeyboardButton{
			{Text: "Назад", CallbackData: cbModels},
		},
	)

	return sb.String(), &models.InlineKeyboardMarkup{InlineKeyboard: rows}, nil
}

func (h *Handler) buildDeleteModelConfirmView(ctx context.Context, userID int64, modelID string) (string, *models.InlineKeyboardMarkup, error) {
	m, err := h.store.GetModel(ctx, userID, modelID)
	if err != nil {
		return "", nil, err
	}

	text := fmt.Sprintf("Удалить модель <b>%s</b>?", html.EscapeString(m.DisplayName))
	markup := &models.InlineKeyboardMarkup{
		InlineKeyboard: [][]models.InlineKeyboardButton{
			{
				{Text: "Да, удалить", CallbackData: cbModelDrop + modelID},
				{Text: "Отмена", CallbackData: cbModel + modelID},
			},
		},
	}

	return text, markup, nil
}

func (h *Handler) buildPromptsView(ctx context.Context, userID int64) (string, *models.InlineKeyboardMarkup, error) {
	activePrompt, err := h.store.EnsureDefaultPrompt(ctx, userID)
	if err != nil {
		return "", nil, err
	}

	prompts, err := h.store.ListPrompts(ctx, userID)
	if err != nil {
		return "", nil, err
	}

	var rows [][]models.InlineKeyboardButton

	for _, pr := range prompts {
		prefix := ""
		if pr.ID == activePrompt.ID {
			prefix = "[*] "
		}

		rows = append(rows, []models.InlineKeyboardButton{
			{Text: prefix + pr.Name, CallbackData: cbPrompt + pr.ID},
		})
	}

	rows = append(rows,
		[]models.InlineKeyboardButton{
			{Text: "+ Добавить промпт", CallbackData: cbPromptNew},
		},
		[]models.InlineKeyboardButton{
			{Text: "Назад", CallbackData: cbSettings},
		},
	)

	text := "<b>Промпты</b>\n\nАктивный промпт отмечен [*]. Нажми на пресет, чтобы выбрать или отредактировать:"

	return text, &models.InlineKeyboardMarkup{InlineKeyboard: rows}, nil
}

func (h *Handler) buildPromptView(ctx context.Context, userID int64, promptID string) (string, *models.InlineKeyboardMarkup, error) {
	pr, err := h.store.GetPrompt(ctx, userID, promptID)
	if err != nil {
		return "", nil, err
	}

	settings, err := h.store.GetUserSettings(ctx, userID)
	if err != nil {
		return "", nil, err
	}

	isActive := settings.ActivePromptID == pr.ID

	var sb strings.Builder
	sb.WriteString("<b>")
	sb.WriteString(html.EscapeString(pr.Name))
	sb.WriteString("</b>\n\n")
	sb.WriteString(html.EscapeString(truncateRunes(pr.Body, 1200)))

	if isActive {
		sb.WriteString("\n\nСтатус: активный промпт")
	}

	var rows [][]models.InlineKeyboardButton

	if !isActive {
		rows = append(rows, []models.InlineKeyboardButton{
			{Text: "Сделать активным", CallbackData: cbPromptSet + pr.ID},
		})
	}

	rows = append(rows,
		[]models.InlineKeyboardButton{
			{Text: "Название", CallbackData: cbPromptEdit + pr.ID + ":name"},
			{Text: "Текст", CallbackData: cbPromptEdit + pr.ID + ":body"},
		},
		[]models.InlineKeyboardButton{
			{Text: "Удалить промпт", CallbackData: cbPromptDel + pr.ID},
		},
		[]models.InlineKeyboardButton{
			{Text: "Назад", CallbackData: cbPrompts},
		},
	)

	return sb.String(), &models.InlineKeyboardMarkup{InlineKeyboard: rows}, nil
}

func (h *Handler) buildDeletePromptConfirmView(ctx context.Context, userID int64, promptID string) (string, *models.InlineKeyboardMarkup, error) {
	pr, err := h.store.GetPrompt(ctx, userID, promptID)
	if err != nil {
		return "", nil, err
	}

	text := fmt.Sprintf("Удалить промпт <b>%s</b>?", html.EscapeString(pr.Name))
	markup := &models.InlineKeyboardMarkup{
		InlineKeyboard: [][]models.InlineKeyboardButton{
			{
				{Text: "Да, удалить", CallbackData: cbPromptDrop + promptID},
				{Text: "Отмена", CallbackData: cbPrompt + promptID},
			},
		},
	}

	return text, markup, nil
}

func (h *Handler) newProviderDialog(userID int64, kind string) *dialog {
	var (
		name    string
		baseURL string
		apiKey  string
	)

	meta := lookupProviderMeta(kind)

	return &dialog{
		steps: []dialogStep{
			providerNameStep(&name),
			providerURLStep(meta, &baseURL),
			providerKeyStep("Отправь API-ключ.", &apiKey),
		},
		finish: func(ctx context.Context) (dialogResult, error) {
			p, err := h.store.CreateProvider(ctx, userID, kind, name, baseURL, apiKey)
			if err != nil {
				return dialogResult{}, err
			}

			nextModelDlg, err := h.newModelDialog(ctx, userID, p.ID)
			if err != nil {
				return dialogResult{}, err
			}

			return dialogResult{
				notice:    fmt.Sprintf("Ключ сохранен (%s). Провайдер \"%s\" подключен, теперь добавь модель.", formatKeyHint(p.KeyHint), p.Name),
				nextSteps: nextModelDlg,
			}, nil
		},
	}
}

func (h *Handler) editProviderDialog(ctx context.Context, userID int64, providerID, field string) (*dialog, error) {
	providers, err := h.store.ListProviders(ctx, userID)
	if err != nil {
		return nil, err
	}

	var cur store.Provider

	found := false

	for _, item := range providers {
		if item.ID == providerID {
			cur = item
			found = true

			break
		}
	}

	if !found {
		return nil, store.ErrNotFound
	}

	var (
		name    = cur.Name
		baseURL = cur.BaseURL
		apiKey  string
		steps   []dialogStep
	)

	switch field {
	case "name":
		steps = []dialogStep{providerNameStep(&name)}
	case "url":
		steps = []dialogStep{
			providerURLStep(lookupProviderMeta(cur.Kind), &baseURL),
			providerKeyStep("При смене адреса API нужно заново ввести ключ. Отправь API-ключ.", &apiKey),
		}
	case "key":
		steps = []dialogStep{providerKeyStep("Отправь новый API-ключ.", &apiKey)}
	default:
		return nil, errors.New("unknown provider field")
	}

	return &dialog{
		steps: steps,
		finish: func(ctx context.Context) (dialogResult, error) {
			updated, err := h.store.UpdateProvider(ctx, userID, providerID, name, baseURL, apiKey)
			if err != nil {
				return dialogResult{}, err
			}

			if h.llmReg != nil {
				h.llmReg.Invalidate(providerID)
			}

			notice := "Провайдер обновлен."
			if apiKey != "" {
				notice = fmt.Sprintf("Ключ обновлен (%s).", formatKeyHint(updated.KeyHint))
			}

			return dialogResult{
				notice: notice,
				showView: func(vCtx context.Context) (string, any, error) {
					return h.buildProviderView(vCtx, userID, providerID)
				},
			}, nil
		},
	}, nil
}

func (h *Handler) newModelDialog(ctx context.Context, userID int64, providerID string) (*dialog, error) {
	providers, err := h.store.ListProviders(ctx, userID)
	if err != nil {
		return nil, err
	}

	var p store.Provider

	found := false

	for _, item := range providers {
		if item.ID == providerID {
			p = item
			found = true

			break
		}
	}

	if !found {
		return nil, store.ErrNotFound
	}

	meta := lookupProviderMeta(p.Kind)

	var (
		modelName   string
		displayName string
	)

	return &dialog{
		steps: []dialogStep{
			modelNameStep(meta.exampleID, &modelName),
			modelDisplayStep(&displayName),
		},
		finish: func(ctx context.Context) (dialogResult, error) {
			m, err := h.store.CreateModel(ctx, userID, providerID, modelName, displayName, nil, 0)
			if err != nil {
				return dialogResult{}, err
			}

			return dialogResult{
				notice: fmt.Sprintf("Модель \"%s\" добавлена.", m.DisplayName),
				showView: func(vCtx context.Context) (string, any, error) {
					return h.buildModelView(vCtx, userID, m.ID, "")
				},
			}, nil
		},
	}, nil
}

func (h *Handler) editModelDialog(ctx context.Context, userID int64, modelID, field string) (*dialog, error) {
	cur, err := h.store.GetModel(ctx, userID, modelID)
	if err != nil {
		return nil, err
	}

	var (
		modelName   = cur.Name
		displayName = cur.DisplayName
		temperature = cur.Temperature
		maxTokens   = cur.MaxTokens
		step        dialogStep
	)

	switch field {
	case "name":
		meta := lookupProviderMeta(cur.ProviderKind)
		step = modelNameStep(meta.exampleID, &modelName)
	case "display":
		step = modelDisplayStep(&displayName)
	case "temp":
		step = dialogStep{
			prompt:      "Отправь temperature от 0 до 2 (например 0.7) или \"-\", чтобы использовать значение по умолчанию.",
			placeholder: "0.7",
			optional:    true,
			accept: func(v string) error {
				if v == "" {
					temperature = nil

					return nil
				}

				parsed, parseErr := strconv.ParseFloat(strings.ReplaceAll(v, ",", "."), 64)
				if parseErr != nil {
					return invalidInput("Нужно число, например 0.7")
				}

				if parsed < 0 || parsed > 2 {
					return invalidInput("Temperature должна быть от 0 до 2")
				}

				temperature = &parsed

				return nil
			},
		}
	case "tokens":
		step = dialogStep{
			prompt:      "Отправь лимит токенов ответа (например 4000) или \"-\", чтобы убрать лимит.",
			placeholder: "4000",
			optional:    true,
			accept: func(v string) error {
				if v == "" {
					maxTokens = 0

					return nil
				}

				parsed, parseErr := strconv.ParseInt(strings.ReplaceAll(v, " ", ""), 10, 64)
				if parseErr != nil {
					return invalidInput("Нужно целое число, например 4000")
				}

				if parsed < 0 || parsed > 1_000_000 {
					return invalidInput("Лимит токенов должен быть от 0 до 1 000 000")
				}

				maxTokens = parsed

				return nil
			},
		}
	default:
		return nil, errors.New("unknown model field")
	}

	return &dialog{
		steps: []dialogStep{step},
		finish: func(ctx context.Context) (dialogResult, error) {
			if field == "name" && cur.DisplayName == cur.Name {
				displayName = modelName
			}

			if _, err := h.store.UpdateModel(ctx, userID, modelID, modelName, displayName, temperature, maxTokens); err != nil {
				return dialogResult{}, err
			}

			return dialogResult{
				notice: "Модель обновлена.",
				showView: func(vCtx context.Context) (string, any, error) {
					return h.buildModelView(vCtx, userID, modelID, "")
				},
			}, nil
		},
	}, nil
}

func (h *Handler) newPromptDialog(userID int64) *dialog {
	var (
		name string
		body string
	)

	return &dialog{
		steps: []dialogStep{
			promptNameStep(&name),
			promptBodyStep(&body),
		},
		finish: func(ctx context.Context) (dialogResult, error) {
			pr, err := h.store.CreatePrompt(ctx, userID, name, body)
			if err != nil {
				return dialogResult{}, err
			}

			return dialogResult{
				notice: fmt.Sprintf("Промпт \"%s\" добавлен.", pr.Name),
				showView: func(vCtx context.Context) (string, any, error) {
					return h.buildPromptView(vCtx, userID, pr.ID)
				},
			}, nil
		},
	}
}

func (h *Handler) editPromptDialog(ctx context.Context, userID int64, promptID, field string) (*dialog, error) {
	cur, err := h.store.GetPrompt(ctx, userID, promptID)
	if err != nil {
		return nil, err
	}

	var (
		name = cur.Name
		body = cur.Body
		step dialogStep
	)

	switch field {
	case "name":
		step = promptNameStep(&name)
	case "body":
		step = promptBodyStep(&body)
	default:
		return nil, errors.New("unknown prompt field")
	}

	return &dialog{
		steps: []dialogStep{step},
		finish: func(ctx context.Context) (dialogResult, error) {
			if _, err := h.store.UpdatePrompt(ctx, userID, promptID, name, body); err != nil {
				return dialogResult{}, err
			}

			return dialogResult{
				notice: "Промпт обновлен.",
				showView: func(vCtx context.Context) (string, any, error) {
					return h.buildPromptView(vCtx, userID, promptID)
				},
			}, nil
		},
	}, nil
}

func (h *Handler) runModelTest(ctx context.Context, userID int64, modelID string) string {
	if h.llmReg == nil {
		return "LLM не настроен."
	}

	m, p, err := h.store.GetModelWithProvider(ctx, userID, modelID)
	if err != nil {
		return "Модель не найдена."
	}

	client, err := h.llmReg.Client(ctx, toRegistryProvider(p))
	if err != nil {
		return "Ошибка клиента: " + html.EscapeString(err.Error())
	}

	testCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()

	start := time.Now()

	resp, err := client.Complete(testCtx, llm.Request{
		Model:       m.Name,
		System:      "Reply with a short greeting in Russian.",
		Temperature: m.Temperature,
		MaxTokens:   m.MaxTokens,
		Messages: []llm.Message{
			{Role: llm.RoleUser, Content: "ping"},
		},
	})
	if err != nil {
		return "Проверка не прошла: " + html.EscapeString(describeLLMError(err))
	}

	took := time.Since(start).Round(100 * time.Millisecond).Seconds()

	return fmt.Sprintf("OK (%.1f c): %s", took, html.EscapeString(truncateRunes(strings.TrimSpace(resp.Text), testReplyMaxLen)))
}

func (h *Handler) startDialog(ctx context.Context, userID, chatID int64, d *dialog) {
	first := h.dialogs.start(userID, d)
	h.sendDialogPrompt(ctx, chatID, first)
}

func (h *Handler) sendDialogPrompt(ctx context.Context, chatID int64, step dialogStep) {
	_, err := h.api.SendMessage(ctx, &tgbot.SendMessageParams{
		ChatID: chatID,
		Text:   step.prompt + "\n\nОтменить: /cancel",
		ReplyMarkup: &models.ForceReply{
			ForceReply:            true,
			InputFieldPlaceholder: step.placeholder,
		},
	})
	if err != nil {
		h.logger.Error("send dialog prompt failed", "err", err)
	}
}

func (h *Handler) handleDialogAnswer(ctx context.Context, msg *models.Message) {
	userID := msg.From.ID
	chatID := msg.Chat.ID

	reply, ok, err := h.dialogs.answer(ctx, userID, msg.Text)
	if !ok {
		return
	}

	if reply.deleteInput {
		if _, delErr := h.api.DeleteMessage(ctx, &tgbot.DeleteMessageParams{
			ChatID:    chatID,
			MessageID: msg.ID,
		}); delErr != nil {
			h.logger.Warn("delete secret dialog input failed", "err", delErr)
			h.sendText(ctx, chatID, "Не удалось удалить сообщение с API-ключом, удали его вручную.")
		}
	}

	if err != nil {
		h.logger.Error("dialog finish failed", "err", err)
		h.sendText(ctx, chatID, "Не удалось сохранить изменения.")

		return
	}

	if reply.notice != "" {
		h.sendText(ctx, chatID, reply.notice)
	}

	if reply.nextPrompt != nil {
		h.sendDialogPrompt(ctx, chatID, *reply.nextPrompt)

		return
	}

	if reply.result == nil {
		return
	}

	if reply.result.nextSteps != nil {
		h.startDialog(ctx, userID, chatID, reply.result.nextSteps)

		return
	}

	if reply.result.showView != nil {
		text, markup, viewErr := reply.result.showView(ctx)
		if viewErr != nil {
			h.logger.Error("render view after dialog failed", "err", viewErr)

			return
		}

		_, sendErr := h.api.SendMessage(ctx, &tgbot.SendMessageParams{
			ChatID:      chatID,
			Text:        text,
			ParseMode:   models.ParseModeHTML,
			ReplyMarkup: markup,
		})
		if sendErr != nil {
			h.logger.Error("send view after dialog failed", "err", sendErr)
		}
	}
}

func (h *Handler) editHTMLView(ctx context.Context, chatID int64, msgID int, build func() (string, *models.InlineKeyboardMarkup, error)) {
	text, markup, err := build()
	if err != nil {
		h.logger.Error("build inline view failed", "err", err)

		return
	}

	h.editInlineHTML(ctx, chatID, msgID, text, markup)
}

func (h *Handler) editInlineHTML(ctx context.Context, chatID int64, msgID int, text string, markup *models.InlineKeyboardMarkup) {
	_, err := h.api.EditMessageText(ctx, &tgbot.EditMessageTextParams{
		ChatID:      chatID,
		MessageID:   msgID,
		Text:        text,
		ParseMode:   models.ParseModeHTML,
		ReplyMarkup: inlineReplyMarkup(markup),
	})
	if err != nil && !strings.Contains(err.Error(), "message is not modified") {
		h.logger.Warn("edit inline html message failed", "err", err)
	}
}

func providerNameStep(dst *string) dialogStep {
	return dialogStep{
		prompt:      "Как назвать провайдера? Например, \"Мой OpenRouter\".",
		placeholder: "Название провайдера",
		accept: func(v string) error {
			n := utf8.RuneCountInString(strings.TrimSpace(v))
			if n == 0 || n > 64 {
				return invalidInput("Название должно быть от 1 до 64 символов.")
			}

			*dst = strings.TrimSpace(v)

			return nil
		},
	}
}

func providerURLStep(meta providerKindMeta, dst *string) dialogStep {
	prompt := "Отправь адрес API или \"-\" для стандартного: " + meta.defaultURL
	if meta.kind == registry.ProviderOpenAI {
		prompt = "Отправь адрес OpenAI-совместимого API (например https://api.example.com/v1) или \"-\" для OpenAI."
	}

	return dialogStep{
		prompt:      prompt,
		placeholder: "https://...",
		optional:    true,
		accept: func(v string) error {
			raw := strings.TrimSpace(v)
			if raw == "" {
				*dst = ""

				return nil
			}

			parsed, err := url.Parse(raw)
			if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" || parsed.User != nil {
				return invalidInput("Адрес API должен быть ссылкой вида https://host/path")
			}

			*dst = raw

			return nil
		},
	}
}

func providerKeyStep(prompt string, dst *string) dialogStep {
	return dialogStep{
		prompt:      prompt + " Я сразу удалю сообщение с ним и сохраню ключ в зашифрованном виде.",
		placeholder: "API-ключ",
		secret:      true,
		accept: func(v string) error {
			trimmed := strings.TrimSpace(v)
			if trimmed == "" {
				return invalidInput("Нужен API-ключ.")
			}

			if len(trimmed) > 1024 {
				return invalidInput("Слишком длинный API-ключ.")
			}

			*dst = trimmed

			return nil
		},
	}
}

func modelNameStep(example string, dst *string) dialogStep {
	return dialogStep{
		prompt:      fmt.Sprintf("Отправь ID модели у провайдера (например %s).", example),
		placeholder: example,
		accept: func(v string) error {
			trimmed := strings.TrimSpace(v)
			n := utf8.RuneCountInString(trimmed)

			if n == 0 || n > 128 {
				return invalidInput("ID модели должен быть от 1 до 128 символов.")
			}

			*dst = trimmed

			return nil
		},
	}
}

func modelDisplayStep(dst *string) dialogStep {
	return dialogStep{
		prompt:      "Как показывать модель в меню? Отправь \"-\", чтобы использовать ее ID.",
		placeholder: "Короткое имя",
		optional:    true,
		accept: func(v string) error {
			trimmed := strings.TrimSpace(v)
			if utf8.RuneCountInString(trimmed) > 64 {
				return invalidInput("Название модели должно быть не длиннее 64 символов.")
			}

			*dst = trimmed

			return nil
		},
	}
}

func promptNameStep(dst *string) dialogStep {
	return dialogStep{
		prompt:      "Как назвать пресет промпта? Например, \"Краткий разбор\" или \"Код\".",
		placeholder: "Название промпта",
		accept: func(v string) error {
			trimmed := strings.TrimSpace(v)
			n := utf8.RuneCountInString(trimmed)

			if n == 0 || n > 64 {
				return invalidInput("Название промпта должно быть от 1 до 64 символов.")
			}

			*dst = trimmed

			return nil
		},
	}
}

func promptBodyStep(dst *string) dialogStep {
	return dialogStep{
		prompt:      "Отправь текст промпта для анализа скриншота.",
		placeholder: "Текст промпта",
		accept: func(v string) error {
			trimmed := strings.TrimSpace(v)
			n := utf8.RuneCountInString(trimmed)

			if n == 0 || n > 8000 {
				return invalidInput("Текст промпта должен быть от 1 до 8000 символов.")
			}

			*dst = trimmed

			return nil
		},
	}
}

func formatKeyHint(hint string) string {
	if hint == "" {
		return "сохранен"
	}

	return "****" + html.EscapeString(hint)
}

func toRegistryProvider(p store.Provider) registry.Provider {
	return registry.Provider{
		ID:      p.ID,
		Kind:    registry.ProviderKind(p.Kind),
		BaseURL: p.BaseURL,
		APIKey:  p.APIKey,
	}
}
