package providers

// BrowserChatSpec defines pure-DOM selectors (never Playwright pseudo-selectors) for a web AI chat UI.
type BrowserChatSpec struct {
	ID             string   `json:"id"`
	URL            string   `json:"url"`
	LoginURL       string   `json:"loginUrl"`
	AuthCookieHint []string `json:"authCookieHint"`
	Composers      []string `json:"composers"`
	Messages       []string `json:"messages"`
	MessageContent []string `json:"messageContent"`
	Send           []string `json:"send"`
	Stop           []string `json:"stop"`
	ModelPickers   []string `json:"modelPickers"`
}

// BrowserSpecs maps browser-driven providers (ChatGPT, Claude, Gemini, Grok, Mistral) to pure-DOM specs.
var BrowserSpecs = map[string]BrowserChatSpec{
	"chatgpt": {
		ID:             "chatgpt",
		URL:            "https://chatgpt.com/",
		LoginURL:       "https://chatgpt.com/",
		AuthCookieHint: []string{"__Secure-next-auth.session-token", "__Secure-authjs.session-token"},
		Composers: []string{
			`#prompt-textarea`,
			`div[contenteditable="true"][id="prompt-textarea"]`,
			`textarea[data-id="root"]`,
			`[role="textbox"][contenteditable="true"]`,
		},
		Messages: []string{
			`[data-message-author-role="assistant"]`,
			`article[data-testid^="conversation-turn-"]:has([data-message-author-role="assistant"])`,
		},
		MessageContent: []string{`.markdown`, `.prose`},
		Send: []string{
			`button[data-testid="send-button"]`,
			`button[aria-label="Send prompt" i]`,
			`button[aria-label="Send message" i]`,
			`button[aria-label="Отправить сообщение" i]`,
		},
		Stop: []string{
			`button[data-testid="stop-button"]`,
			`button[aria-label="Stop streaming" i]`,
			`button[aria-label="Stop generating" i]`,
			`button[aria-label="Остановить ответ" i]`,
		},
		ModelPickers: []string{
			`button[data-testid="model-switcher-dropdown-button"]`,
			`button[aria-label*="Model selector" i]`,
		},
	},
	"claude": {
		ID:             "claude",
		URL:            "https://claude.ai/new",
		LoginURL:       "https://claude.ai/login",
		AuthCookieHint: []string{"sessionKey"},
		Composers: []string{
			`[data-testid="chat-input"] [contenteditable="true"]`,
			`div.ProseMirror[contenteditable="true"]`,
			`fieldset [contenteditable="true"]`,
			`[role="textbox"][contenteditable="true"]`,
			`textarea`,
		},
		Messages: []string{
			`[data-message-author-role="assistant"]`,
			`[data-testid="assistant-message"]`,
			`.font-claude-response`,
			`.font-claude-message`,
		},
		MessageContent: []string{`.standard-markdown`, `.markdown`},
		Send: []string{
			`button[data-testid="send-button"]`,
			`button[aria-label="Send message" i]`,
			`button[aria-label="Отправить сообщение" i]`,
			`button[aria-label="Send" i]`,
		},
		Stop: []string{
			`button[data-testid="stop-button"]`,
			`button[aria-label="Stop response" i]`,
			`button[aria-label="Stop generating" i]`,
			`button[aria-label="Остановить ответ" i]`,
			`button[aria-label="Stop" i]`,
		},
		ModelPickers: []string{
			`button[data-testid="model-selector-dropdown"]`,
			`button[data-testid="model-selector"]`,
		},
	},
	"gemini": {
		ID:             "gemini",
		URL:            "https://gemini.google.com/app",
		LoginURL:       "https://gemini.google.com/app",
		AuthCookieHint: []string{"__Secure-1PSID", "SAPISID"},
		Composers: []string{
			`rich-textarea [contenteditable="true"]`,
			`div.ql-editor[contenteditable="true"]`,
			`[role="textbox"][contenteditable="true"]`,
			`textarea`,
		},
		Messages: []string{
			`model-response`,
			`[data-message-author-role="assistant"]`,
			`.model-response-text`,
		},
		MessageContent: []string{`message-content`, `.model-response-text`, `.markdown-main-panel`},
		Send: []string{
			`button[aria-label="Send message" i]`,
			`button[aria-label="Отправить сообщение" i]`,
			`button[aria-label="Send" i]`,
			`button[aria-label="Отправить" i]`,
			`button.send-button`,
		},
		Stop: []string{
			`button[aria-label="Stop response" i]`,
			`button[aria-label="Stop generating" i]`,
			`button[aria-label="Остановить ответ" i]`,
			`button[aria-label="Stop" i]`,
			`button.stop-button`,
		},
		ModelPickers: []string{
			`button[data-test-id="bard-mode-menu-button"]`,
			`button[data-testid="model-selector"]`,
		},
	},
	"grok": {
		ID:             "grok",
		URL:            "https://grok.com/",
		LoginURL:       "https://grok.com/",
		AuthCookieHint: []string{"sso", "xai_session", "auth_token"},
		Composers: []string{
			`textarea`,
			`div[contenteditable="true"]`,
			`[role="textbox"][contenteditable="true"]`,
		},
		Messages: []string{
			`[data-message-author-role="assistant"]`,
			`[data-testid="assistant-message"]`,
			`.message-bubble`,
		},
		MessageContent: []string{`.markdown`, `.prose`},
		Send: []string{
			`button[type="submit"]`,
			`button[aria-label="Submit" i]`,
			`button[aria-label="Send" i]`,
		},
		Stop: []string{
			`button[aria-label="Stop" i]`,
			`button[aria-label="Stop generating" i]`,
		},
		ModelPickers: []string{
			`button[data-testid="model-selector"]`,
		},
	},
	"mistral": {
		ID:             "mistral",
		URL:            "https://chat.mistral.ai/chat",
		LoginURL:       "https://chat.mistral.ai/",
		AuthCookieHint: []string{"ory_session", "cf_clearance"},
		Composers: []string{
			`textarea`,
			`[role="textbox"][contenteditable="true"]`,
		},
		Messages: []string{
			`[data-message-author-role="assistant"]`,
			`[data-testid="assistant-message"]`,
		},
		MessageContent: []string{`.prose`, `.markdown`},
		Send: []string{
			`button[type="submit"]`,
			`button[aria-label="Send" i]`,
		},
		Stop: []string{
			`button[aria-label="Stop" i]`,
			`button[data-testid="stop-button"]`,
		},
		ModelPickers: []string{
			`button[data-testid="model-selector"]`,
		},
	},
}
