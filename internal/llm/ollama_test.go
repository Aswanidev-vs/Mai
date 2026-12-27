package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/user/mai/pkg/interfaces"
	"github.com/user/mai/pkg/models"
)

func newProvider(systemPrompt string, numCtx int) *OllamaProvider {
	return NewOllamaProvider("test-model", "http://localhost:11434/api/generate", systemPrompt, nil, OllamaOptions{NumCtx: numCtx})
}

// The persona must ride a system MESSAGE: Ollama's /api/chat has no top-level
// "system" field, so a persona sent there is silently dropped and the model
// answers as a generic assistant.
func TestBuildChatMessages_PersonaLeadsAsSystemMessage(t *testing.T) {
	p := newProvider("You are Mai.", 0)
	history := []interfaces.ChatMessage{
		{Role: "user", Content: "hello"},
		{Role: "assistant", Content: "hey"},
		{Role: "user", Content: "can you sing?"},
	}

	got := p.buildChatMessages(history, interfaces.GenerationOptions{})

	require.Len(t, got, len(history)+1)
	assert.Equal(t, "system", got[0].Role)
	assert.Equal(t, "You are Mai.", got[0].Content)
	assert.Equal(t, history, got[1:])
}

func TestBuildChatMessages_NoSystemPrompt(t *testing.T) {
	p := newProvider("", 0)
	history := []interfaces.ChatMessage{{Role: "user", Content: "hello"}}

	got := p.buildChatMessages(history, interfaces.GenerationOptions{})

	assert.Equal(t, history, got)
}

// Without a pinned window there is nothing to budget against.
func TestBuildChatMessages_UnpinnedKeepsHistory(t *testing.T) {
	p := newProvider("persona", 0)
	history := make([]interfaces.ChatMessage, 0, 40)
	for i := 0; i < 20; i++ {
		history = append(history,
			interfaces.ChatMessage{Role: "user", Content: strings.Repeat("context ", 50)},
			interfaces.ChatMessage{Role: "assistant", Content: "sure"},
		)
	}

	got := p.buildChatMessages(history, interfaces.GenerationOptions{MaxTokens: 280})

	assert.Len(t, got, len(history)+1)
}

// An over-long history must lose its oldest pairs — never the persona, and
// never the turn being answered: Ollama drops messages from the front of the
// prompt when it overflows, which would otherwise erase the persona.
func TestBuildChatMessages_TrimsOldestHistory(t *testing.T) {
	p := newProvider("You are Mai.", 1024)
	history := []interfaces.ChatMessage{{Role: "user", Content: "current question"}}
	for i := 0; i < 20; i++ {
		history = append([]interfaces.ChatMessage{
			{Role: "user", Content: strings.Repeat("older turn ", 40)},
			{Role: "assistant", Content: "reply"},
		}, history...)
	}

	got := p.buildChatMessages(history, interfaces.GenerationOptions{MaxTokens: 280})

	require.NotEmpty(t, got)
	assert.Equal(t, "system", got[0].Role)
	assert.Equal(t, "You are Mai.", got[0].Content)
	last := got[len(got)-1]
	assert.Equal(t, "current question", last.Content)
	assert.Less(t, len(got), len(history)+1)
	assert.LessOrEqual(t, messageTokens(got)+chatTemplateOverheadTokens+280, 1024)
}

// When trimming is needed the history is dropped to a low watermark (60% of
// the budget), not the minimum that fits: any trim breaks llama-server's KV
// prefix cache, so headroom keeps the next turns cache-hit instead of
// re-prefilling the prompt every turn.
func TestBuildChatMessages_TrimsToLowWatermarkForPrefixCache(t *testing.T) {
	p := newProvider("You are Mai.", 1024)
	history := []interfaces.ChatMessage{{Role: "user", Content: "current question"}}
	for i := 0; i < 20; i++ {
		history = append([]interfaces.ChatMessage{
			{Role: "user", Content: strings.Repeat("older turn ", 40)},
			{Role: "assistant", Content: "reply"},
		}, history...)
	}

	got := p.buildChatMessages(history, interfaces.GenerationOptions{MaxTokens: 280})
	budget := 1024 - 280 - chatTemplateOverheadTokens
	target := budget * 60 / 100
	used := messageTokens(got) + chatTemplateOverheadTokens
	assert.LessOrEqual(t, used, target, "trimmed prompt must sit at/below the low watermark")
	assert.Equal(t, "system", got[0].Role)
	assert.Equal(t, "current question", got[len(got)-1].Content)
}

// The current turn is kept even when it alone is larger than the budget: it is
// the only part of the conversation the reply can be about.
func TestBuildChatMessages_KeepsOversizedCurrentTurn(t *testing.T) {
	p := newProvider("persona", 512)
	msg := interfaces.ChatMessage{Role: "user", Content: strings.Repeat("long ", 400)}

	got := p.buildChatMessages([]interfaces.ChatMessage{msg}, interfaces.GenerationOptions{MaxTokens: 280})

	require.Len(t, got, 2)
	assert.Equal(t, msg, got[len(got)-1])
}

// "-1" (never unload) must serialize as the NUMBER -1 — Ollama maps any
// negative numeric keep_alive to residency-forever. Empty falls back to the
// 10m pin; duration strings pass through trimmed.
func TestKeepAliveValue(t *testing.T) {
	assert.Equal(t, "10m", KeepAliveValue(""))
	assert.Equal(t, "10m", KeepAliveValue("   "))
	assert.Equal(t, -1, KeepAliveValue("-1"))
	assert.Equal(t, -1, KeepAliveValue(" -1 "))
	assert.Equal(t, "30m", KeepAliveValue("30m"))
	assert.Equal(t, "0", KeepAliveValue("0"))
}

// The resolved keep_alive must reach the wire on generation requests.
func TestGenerateSendsConfiguredKeepAlive(t *testing.T) {
	var sent map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &sent)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"response":"ok"}`))
	}))
	defer srv.Close()

	p := NewOllamaProvider("m", srv.URL+"/api/generate", "", nil, OllamaOptions{KeepAlive: "-1"})
	_, err := p.Generate(context.Background(), "hi", interfaces.GenerationOptions{})
	require.NoError(t, err)
	assert.Equal(t, float64(-1), sent["keep_alive"])
}

// Warmup must force a real (1-token) load carrying the SAME num_ctx/num_gpu
// split as real turns — warming with different options would just pay a
// second load on the first turn.
func TestWarmupLoadsModelWithPinnedOptions(t *testing.T) {
	var sent map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/tags":
			_, _ = w.Write([]byte(`{"models":[]}`))
		case "/api/generate":
			body, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(body, &sent)
			_, _ = w.Write([]byte(`{"response":"x"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := NewOllamaProvider("m", srv.URL+"/api/generate", "", nil, OllamaOptions{NumCtx: 4096, NumGPU: 999, KeepAlive: "-1"})
	require.NoError(t, p.Warmup(context.Background()))
	assert.Equal(t, float64(-1), sent["keep_alive"])
	opts, ok := sent["options"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, float64(1), opts["num_predict"])
	assert.Equal(t, float64(4096), opts["num_ctx"])
	assert.Equal(t, float64(999), opts["num_gpu"])
}

// Warmup runs on a background goroutine at startup, so its readiness loop
// must honor context cancellation promptly instead of riding out the full
// 45s deadline — otherwise the goroutine outlives shutdown (a leak).
func TestWarmupHonorsContextCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL + "/api/generate"
	srv.Close() // nothing listening: every probe fails fast

	p := NewOllamaProvider("m", url, "", nil, OllamaOptions{})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	start := time.Now()
	err := p.Warmup(ctx)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 10*time.Second,
		"warmup must return on cancellation, not after its 45s readiness deadline")
}

// A cloud-only factory must not warm anything.
func TestWarmupLocalSkipsCloudOnly(t *testing.T) {
	var cfg models.Config
	cfg.LLM.Provider = "openai"
	cfg.LLM.HybridMode = false
	f := NewFactory(cfg)
	assert.NoError(t, f.WarmupLocal(context.Background()))
}

func TestEstimateTokens(t *testing.T) {
	assert.Equal(t, 0, estimateTokens(""))
	assert.Equal(t, 1, estimateTokens("abc"))
	assert.Equal(t, 1, estimateTokens("abcd"))
	assert.Equal(t, 3, estimateTokens(strings.Repeat("a", 10)))
}
