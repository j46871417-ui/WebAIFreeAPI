package providers

import "strings"

// SessionStatus honestly separates saved cookies from verified live generation.
type SessionStatus string

const (
	StatusNone     SessionStatus = "none"
	StatusSaved    SessionStatus = "saved"
	StatusVerified SessionStatus = "verified"
	StatusError    SessionStatus = "error"
)

// StatusLabel returns the Russian UI label for SessionStatus.
func StatusLabel(s SessionStatus) string {
	switch s {
	case StatusSaved:
		return "Сессия сохранена — генерация не проверена"
	case StatusVerified:
		return "Генерация подтверждена"
	case StatusError:
		return "Ошибка проверки"
	default:
		return "Сессия не сохранена"
	}
}

// ModelSpec describes a single model exposed by a provider and /v1/models.
type ModelSpec struct {
	ID         string   `json:"id"`
	Label      string   `json:"label"`
	APIModel   string   `json:"apiModel,omitempty"`
	WebLabels  []string `json:"webLabels,omitempty"`
	WebDefault bool     `json:"webDefault,omitempty"`
	Reasoning  bool     `json:"reasoning,omitempty"`
	Vision     bool     `json:"vision,omitempty"`
	Legacy     bool     `json:"legacy,omitempty"`
}

// ProviderSpec describes a supported AI web service.
type ProviderSpec struct {
	ID                 string      `json:"id"`
	Label              string      `json:"label"`
	Host               string      `json:"host"`
	BaseURL            string      `json:"baseUrl"`
	LoginURL           string      `json:"loginUrl"`
	DefaultModel       string      `json:"defaultModel"`
	SupportsDirectHTTP bool        `json:"supportsDirectHttp"`
	Models             []ModelSpec `json:"models"`
}

// Catalog defines all 7 providers and their supported models consistently across API and UI.
var Catalog = []ProviderSpec{
	{
		ID:                 "deepseek",
		Label:              "DeepSeek",
		Host:               "chat.deepseek.com",
		BaseURL:            "https://chat.deepseek.com",
		LoginURL:           "https://chat.deepseek.com/",
		DefaultModel:       "deepseek-v4-flash",
		SupportsDirectHTTP: true,
		Models: []ModelSpec{
			{ID: "deepseek-v4-flash", Label: "DeepSeek v4 Flash", WebDefault: true},
			{ID: "deepseek-v4-pro", Label: "DeepSeek v4 Pro (R1)", APIModel: "expert", Reasoning: true},
			{ID: "deepseek-v4-vision", Label: "DeepSeek v4 Vision", APIModel: "vision", Vision: true},
			{ID: "deepseek-chat", Label: "DeepSeek Chat", Legacy: true},
			{ID: "deepseek-reasoner", Label: "DeepSeek Reasoner", APIModel: "expert", Reasoning: true, Legacy: true},
		},
	},
	{
		ID:                 "qwen",
		Label:              "Qwen",
		Host:               "chat.qwen.ai",
		BaseURL:            "https://chat.qwen.ai",
		LoginURL:           "https://chat.qwen.ai/",
		DefaultModel:       "qwen3.7-plus",
		SupportsDirectHTTP: false,
		Models: []ModelSpec{
			{ID: "qwen3.7-plus", Label: "Qwen3.7 Plus", APIModel: "qwen3.7-plus", WebDefault: true},
			{ID: "qwen3.8-max", Label: "Qwen3.8 Max", APIModel: "qwen3.8-max", Reasoning: true, Vision: true},
			{ID: "qwen3.7-max", Label: "Qwen3.7 Max", APIModel: "qwen3.7-max"},
			{ID: "qwen3.6-plus", Label: "Qwen3.6 Plus", APIModel: "qwen3.6-plus"},
			{ID: "qwen3-coder-plus", Label: "Qwen3 Coder", APIModel: "qwen3-coder-plus"},
		},
	},
	{
		ID:                 "chatgpt",
		Label:              "ChatGPT",
		Host:               "chatgpt.com",
		BaseURL:            "https://chatgpt.com",
		LoginURL:           "https://chatgpt.com/",
		DefaultModel:       "chatgpt-web",
		SupportsDirectHTTP: false,
		Models: []ModelSpec{
			{ID: "chatgpt-web", Label: "ChatGPT (веб-сессия)", WebDefault: true},
			{ID: "gpt-5.5-instant", Label: "GPT-5.5 Instant", WebLabels: []string{"Instant", "Мгновенный", "ChatGPT", "Auto", "Авто", "Default", "GPT-4o"}},
			{ID: "gpt-5.6-sol-medium", Label: "GPT-5.6 Sol · Medium", WebLabels: []string{"Medium", "Средний", "Thinking", "Reasoning"}, Reasoning: true},
			{ID: "gpt-5.6-sol-high", Label: "GPT-5.6 Sol · High", WebLabels: []string{"High", "Высокий"}, Reasoning: true},
			{ID: "gpt-4o", Label: "GPT-4o", WebLabels: []string{"GPT-4o", "4o", "ChatGPT"}, Legacy: true},
		},
	},
	{
		ID:                 "claude",
		Label:              "Claude",
		Host:               "claude.ai",
		BaseURL:            "https://claude.ai",
		LoginURL:           "https://claude.ai/login",
		DefaultModel:       "claude-web",
		SupportsDirectHTTP: false,
		Models: []ModelSpec{
			{ID: "claude-web", Label: "Claude (веб-сессия)", WebDefault: true},
			{ID: "claude-3-7-sonnet", Label: "Claude 3.7 Sonnet", WebLabels: []string{"Sonnet 3.7", "Claude 3.7 Sonnet"}, Reasoning: true},
			{ID: "claude-3-5-sonnet", Label: "Claude 3.5 Sonnet", WebLabels: []string{"Sonnet 3.5", "Claude 3.5 Sonnet"}},
			{ID: "claude-3-5-haiku", Label: "Claude 3.5 Haiku", WebLabels: []string{"Haiku 3.5", "Claude 3.5 Haiku"}},
		},
	},
	{
		ID:                 "gemini",
		Label:              "Gemini",
		Host:               "gemini.google.com",
		BaseURL:            "https://gemini.google.com",
		LoginURL:           "https://gemini.google.com/app",
		DefaultModel:       "gemini-web",
		SupportsDirectHTTP: false,
		Models: []ModelSpec{
			{ID: "gemini-web", Label: "Gemini (веб-сессия)", WebDefault: true},
			{ID: "gemini-2.5-pro", Label: "Gemini 2.5 Pro", WebLabels: []string{"2.5 Pro", "Pro"}, Reasoning: true},
			{ID: "gemini-2.5-flash", Label: "Gemini 2.5 Flash", WebLabels: []string{"2.5 Flash", "Flash"}},
		},
	},
	{
		ID:                 "grok",
		Label:              "Grok",
		Host:               "grok.com",
		BaseURL:            "https://grok.com",
		LoginURL:           "https://grok.com/",
		DefaultModel:       "grok-web",
		SupportsDirectHTTP: false,
		Models: []ModelSpec{
			{ID: "grok-web", Label: "Grok (веб-сессия)", WebDefault: true},
			{ID: "grok-3", Label: "Grok 3", WebLabels: []string{"Grok 3"}},
			{ID: "grok-3-reasoner", Label: "Grok 3 (Thinking)", WebLabels: []string{"Grok 3 (Thinking)", "Think"}, Reasoning: true},
		},
	},
	{
		ID:                 "mistral",
		Label:              "Mistral",
		Host:               "chat.mistral.ai",
		BaseURL:            "https://chat.mistral.ai",
		LoginURL:           "https://chat.mistral.ai/",
		DefaultModel:       "mistral-web",
		SupportsDirectHTTP: false,
		Models: []ModelSpec{
			{ID: "mistral-web", Label: "Le Chat (веб-сессия)", WebDefault: true},
			{ID: "mistral-large", Label: "Mistral Large", WebLabels: []string{"Mistral Large", "Large"}},
			{ID: "mistral-le-chat", Label: "Mistral Le Chat", WebLabels: []string{"Le Chat"}},
		},
	},
}

// GetProvider looks up a provider spec by ID.
func GetProvider(id string) (ProviderSpec, bool) {
	norm := strings.ToLower(strings.TrimSpace(id))
	for _, p := range Catalog {
		if p.ID == norm {
			return p, true
		}
	}
	return ProviderSpec{}, false
}

// FindProviderModel resolves a model ID or provider alias without silently switching providers.
func FindProviderModel(modelOrProvider string) (ProviderSpec, ModelSpec, bool) {
	key := strings.TrimSpace(modelOrProvider)
	if key == "" {
		p, _ := GetProvider("deepseek")
		return p, p.Models[0], true
	}
	lower := strings.ToLower(key)
	for _, p := range Catalog {
		if p.ID == lower {
			for _, m := range p.Models {
				if m.ID == p.DefaultModel {
					return p, m, true
				}
			}
			return p, p.Models[0], true
		}
		for _, m := range p.Models {
			if strings.EqualFold(m.ID, key) {
				return p, m, true
			}
		}
	}
	return ProviderSpec{}, ModelSpec{}, false
}

// OpenAIModelEntry matches GET /v1/models item format.
type OpenAIModelEntry struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
}

// ListOpenAIModels returns all models across all 7 enabled providers.
func ListOpenAIModels() []OpenAIModelEntry {
	var out []OpenAIModelEntry
	for _, p := range Catalog {
		for _, m := range p.Models {
			out = append(out, OpenAIModelEntry{
				ID:      m.ID,
				Object:  "model",
				Created: 1700000000,
				OwnedBy: p.ID,
			})
		}
	}
	return out
}
