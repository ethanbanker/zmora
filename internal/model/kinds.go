package model

// What a provider charges, which decides how it may be used: free ones are
// yours, a subscription is unshared unless its owner explicitly shares a team
// sign-in, metered ones need a price and a daily budget before anything runs.
const (
	Free         = "free"
	Subscription = "subscription"
	Metered      = "metered"
)

// How to talk to it.
const (
	speakClaudeCode = "claude-code"
	speakAnthropic  = "anthropic"
	speakOpenAI     = "openai"
)

// Kind is one sort of provider a person can add. Presets differ only in what is
// filled in for them; "compatible" and "local" take any other server.
type Kind struct {
	ID, Name, Description string
	Speaks                string
	Billing               string // empty: the person says
	URL                   string // fixed address, or the usual one if Local
	Local                 bool   // runs on this machine or network; takes an address, so owners only
	Key                   string // "", "optional" or "required"
	KeyURL                string
	Note                  string
	Models                []string // names it takes, where it has no list to ask for
	checkPath             string   // a free request that fails on a bad key; default /models
	tokensField           string   // default max_tokens
}

var Kinds = []Kind{
	{ID: "local", Name: "Local model server", Description: "llama.cpp, Ollama, LM Studio, vLLM or anything else on your own hardware", Speaks: speakOpenAI, Billing: Free, Local: true, Key: "optional",
		Note: "The address usually ends in /v1. Ollama is on port 11434, LM Studio on 1234, llama.cpp on 8080."},
	{ID: "claude-code", Name: "Claude subscription", Description: "Your own Claude Code, signed in with your own account", Speaks: speakClaudeCode, Billing: Subscription,
		Note: "You sign in with Claude Code itself; this program never sees the credentials. It is unshared unless you explicitly share a team sign-in.", Models: []string{"sonnet", "opus", "haiku"}},
	{ID: "anthropic", Name: "Anthropic API", Description: "Claude, billed by use", Speaks: speakAnthropic, Billing: Metered, URL: "https://api.anthropic.com/v1", Key: "required", KeyURL: "https://platform.claude.com/settings/keys"},
	{ID: "openai", Name: "OpenAI", Description: "Billed by use", Speaks: speakOpenAI, Billing: Metered, URL: "https://api.openai.com/v1", Key: "required", KeyURL: "https://platform.openai.com/api-keys", tokensField: "max_completion_tokens"},
	{ID: "openrouter", Name: "OpenRouter", Description: "Many vendors behind one key; prices are filled in for you", Speaks: speakOpenAI, Billing: Metered, URL: "https://openrouter.ai/api/v1", Key: "required", KeyURL: "https://openrouter.ai/settings/keys", checkPath: "/key"},
	{ID: "deepseek", Name: "DeepSeek", Description: "Billed by use", Speaks: speakOpenAI, Billing: Metered, URL: "https://api.deepseek.com/v1", Key: "required", KeyURL: "https://platform.deepseek.com/api_keys"},
	{ID: "gemini", Name: "Google Gemini", Description: "Billed by use", Speaks: speakOpenAI, Billing: Metered, URL: "https://generativelanguage.googleapis.com/v1beta/openai", Key: "required", KeyURL: "https://aistudio.google.com/apikey"},
	{ID: "mistral", Name: "Mistral", Description: "Billed by use", Speaks: speakOpenAI, Billing: Metered, URL: "https://api.mistral.ai/v1", Key: "required", KeyURL: "https://console.mistral.ai/api-keys"},
	{ID: "groq", Name: "Groq", Description: "Billed by use", Speaks: speakOpenAI, Billing: Metered, URL: "https://api.groq.com/openai/v1", Key: "required", KeyURL: "https://console.groq.com/keys"},
	{ID: "xai", Name: "xAI", Description: "Billed by use", Speaks: speakOpenAI, Billing: Metered, URL: "https://api.x.ai/v1", Key: "required", KeyURL: "https://console.x.ai"},
	{ID: "compatible", Name: "Any other API", Description: "Anything that speaks the OpenAI chat format", Speaks: speakOpenAI, Local: true, Key: "optional",
		Note: "Say whether it charges by use. If it does, it needs prices and a daily budget like the others."},
}

func KindOf(id string) (Kind, bool) {
	for _, k := range Kinds {
		if k.ID == id {
			return k, true
		}
	}
	return Kind{}, false
}
