//go:build unit

// sub2api-package: backend/internal/service
package service

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCodexEvalNativeSender(t *testing.T) {
	for _, chat := range []bool{false, true} {
		name := "responses"
		if chat {
			name = "chat-completions"
		}
		t.Run(name, func(t *testing.T) {
			account := &Account{ID: 17, Name: "selected", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Concurrency: 1, Credentials: map[string]any{"api_key": "fixture-upstream-key", "base_url": "https://api.openai.com", "model_mapping": map[string]any{"requested": "mapped"}}, Extra: map[string]any{"openai_responses_supported": !chat}}
			repo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{17: account}}}
			events := `data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"21"}]}],"usage":{"input_tokens":9,"output_tokens":2}}}` + "\n\n"
			if chat {
				events = "data: {\"id\":\"fixture\",\"model\":\"requested\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"21\"},\"finish_reason\":null}]}\n\ndata: {\"id\":\"fixture\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":2,\"total_tokens\":11}}\n\ndata: [DONE]\n\n"
			}
			upstream := &queuedHTTPUpstream{responses: []*http.Response{newJSONResponse(200, events)}}
			cfg := &config.Config{}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: cfg}
			body := []byte(`{"model":"requested","stream":true,"input":[{"role":"user","content":[{"type":"input_text","text":"complete prompt"}]}],"tools":[{"type":"function","name":"fixture_tool","parameters":{"type":"object"}}],"reasoning":{"effort":"none"},"client_metadata":{"turn_id":"fixture"}}`)
			resp, err := svc.SendCodexEvaluation(context.Background(), 17, body, http.Header{"Authorization": {"Bearer administrator-session"}, "Session-Id": {"fixture-session"}})
			require.NoError(t, err)
			defer resp.Body.Close()
			raw, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Contains(t, string(raw), "response.completed")
			require.Contains(t, string(raw), "21")
			require.Contains(t, string(raw), "input_tokens\":9")
			require.Len(t, upstream.requests, 1)
			req := upstream.requests[0]
			sent, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.Equal(t, "Bearer fixture-upstream-key", req.Header.Get("Authorization"))
			require.Empty(t, req.Header.Get("Session-Id"))
			require.Empty(t, req.Header.Get("Originator"))
			require.Empty(t, req.Header.Get("X-Codex-Window-Id"))
			require.Empty(t, req.Header.Get("OpenAI-Beta"))
			require.NotContains(t, req.Header.Get("User-Agent"), "codex")
			require.Equal(t, "requested", gjson.GetBytes(sent, "model").String())
			require.Contains(t, string(sent), "complete prompt")
			require.Contains(t, string(sent), "fixture_tool")
			if chat {
				require.True(t, strings.HasSuffix(req.URL.Path, "/chat/completions"))
				require.Equal(t, "none", gjson.GetBytes(sent, "reasoning_effort").String())
			} else {
				require.True(t, strings.HasSuffix(req.URL.Path, "/responses"))
				require.Equal(t, "fixture", gjson.GetBytes(sent, "client_metadata.turn_id").String())
			}
			require.Zero(t, repo.clearedErrorID)
			_, err = svc.SendCodexEvaluation(context.Background(), 18, body, nil)
			require.Error(t, err)
			require.Len(t, upstream.requests, 1)
			upstream.responses = []*http.Response{newJSONResponse(401, `{"error":{"message":"fixture authentication failure"}}`)}
			resp, err = svc.SendCodexEvaluation(context.Background(), 17, body, nil)
			require.NoError(t, err)
			raw, err = io.ReadAll(resp.Body)
			resp.Body.Close()
			require.NoError(t, err)
			require.Equal(t, 401, resp.StatusCode)
			require.Contains(t, string(raw), "fixture authentication failure")
			require.Equal(t, int64(17), repo.setErrorID)
			for _, status := range []int{401, 429} {
				upstream.responses = []*http.Response{{StatusCode: status, Header: http.Header{}, Body: codexErrorBody{}}}
				resp, err = svc.SendCodexEvaluation(context.Background(), 17, body, nil)
				require.Error(t, err)
				require.NotNil(t, resp)
				require.Equal(t, status, resp.StatusCode)
				resp.Body.Close()
			}
		})
	}
}

func TestCodexEvalAudioRouting(t *testing.T) {
	const audio = `{"type":"input_audio","audio_url":"data:audio/wav;base64,UklGRg=="}`
	body := []byte(`{"model":"gpt-6.3-astra","stream":true,"input":[{"role":"developer","content":"context"},
		{"role":"user","content":[{"type":"input_text","text":"listen"},` + audio + `]}]}`)
	for _, tc := range []struct {
		name, platform, accountType, baseURL string
		chat, blocked                        bool
	}{
		{"OAuth", PlatformOpenAI, AccountTypeOAuth, "", false, false},
		{"OAuth relay", PlatformOpenAI, AccountTypeOAuth, "https://relay.example.com", false, false},
		{"official", PlatformOpenAI, AccountTypeAPIKey, "https://api.openai.com", false, false},
		{"relay", PlatformOpenAI, AccountTypeAPIKey, "https://relay.example.com/v1", false, false},
		{"upstream", PlatformOpenAI, AccountTypeUpstream, "https://relay.example.com", false, false},
		{"Chat Completions", PlatformOpenAI, AccountTypeAPIKey, "https://relay.example.com", true, true},
		{"Anthropic", PlatformAnthropic, AccountTypeAPIKey, "", false, true},
		{"Antigravity", PlatformAntigravity, AccountTypeAPIKey, "https://relay.example.com", false, true},
		{"Gemini", PlatformGemini, AccountTypeAPIKey, "", false, true},
		{"DeepSeek", PlatformDeepseek, AccountTypeAPIKey, "https://relay.example.com", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := &Account{
				ID: 17, Platform: tc.platform, Type: tc.accountType, Concurrency: 1,
				Credentials: map[string]any{"api_key": "fixture", "base_url": tc.baseURL, "access_token": "fixture"},
				Extra:       map[string]any{"openai_responses_supported": !tc.chat},
			}
			repo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{17: account}}}
			upstream := &queuedHTTPUpstream{responses: []*http.Response{newJSONResponse(200, "")}}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: &config.Config{}}
			headers := http.Header{"X-Openai-Internal-Codex-Responses-Lite": {"true"}}
			resp, err := svc.SendCodexEvaluation(t.Context(), 17, body, headers)
			if tc.blocked {
				require.ErrorIs(t, err, errAudioOnlyOpenAIResponses)
				require.Nil(t, resp)
				require.Empty(t, upstream.requests)
				return
			}
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			require.Len(t, upstream.requests, 1)
			req := upstream.requests[0]
			require.True(t, strings.HasSuffix(req.URL.Path, "/responses"))
			sent, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.JSONEq(t, audio, gjson.GetBytes(sent, "input.1.content.1").Raw)
		})
	}
	normalized, err := normalizeDeepSeekResponsesRequestBody(&Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, body)
	require.NoError(t, err)
	require.Equal(t, body, normalized)
}

type codexErrorBody struct{}

func (codexErrorBody) Read([]byte) (int, error) { return 0, errors.New("fixture body read") }
func (codexErrorBody) Close() error             { return nil }

func TestCodexEvalProviderStreamTermination(t *testing.T) {
	anthropicStart := "data: {\"type\":\"message_start\",\"message\":{\"id\":\"fixture\",\"role\":\"assistant\",\"model\":\"m\"}}\n\n" +
		"data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"The answer may be 21, but\"}}\n\n"
	geminiStart := "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"The answer may be 21, but\"}]}}]}\n\n"
	for _, tc := range []struct {
		name, provider, wire string
		completed            bool
	}{
		{"anthropic EOF uses native finalization", "anthropic", anthropicStart, true},
		{"anthropic done without stop", "anthropic", anthropicStart + "data: [DONE]\n\n", true},
		{"anthropic complete", "anthropic", anthropicStart + "data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"}}\n\ndata: {\"type\":\"message_stop\"}\n\n", true},
		{"anthropic max tokens", "anthropic", anthropicStart + "data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"max_tokens\"}}\n\ndata: {\"type\":\"message_stop\"}\n\n", false},
		{"gemini EOF", "gemini", geminiStart, true},
		{"gemini done without finish", "gemini", geminiStart + "data: [DONE]\n\n", true},
		{"gemini complete", "gemini", geminiStart + "data: {\"candidates\":[{\"finishReason\":\"STOP\"}]}\n\n", true},
		{"gemini max tokens", "gemini", geminiStart + "data: {\"candidates\":[{\"finishReason\":\"MAX_TOKENS\"}]}\n\n", true},
		{"gemini safety", "gemini", geminiStart + "data: {\"candidates\":[{\"finishReason\":\"SAFETY\"}]}\n\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := io.NopCloser(strings.NewReader(tc.wire))
			var stream io.ReadCloser
			if tc.provider == "anthropic" {
				stream = &codexAnthropicStream{body: body, reader: bufio.NewReader(body), state: apicompat.NewAnthropicEventToResponsesState(), model: "m"}
			} else {
				stream = &codexGeminiStream{body: body, reader: bufio.NewReader(body), model: "m"}
			}
			defer stream.Close()
			raw, err := io.ReadAll(stream)
			require.NoError(t, err)
			if tc.completed {
				require.Contains(t, string(raw), "response.completed")
			} else {
				require.NotContains(t, string(raw), "response.completed", "partial answers must not pass evaluation")
				require.True(t, strings.Contains(string(raw), "event: error") || strings.Contains(string(raw), "response.incomplete"), string(raw))
			}
		})
	}
}

func TestCodexEvalAntigravityAPIKeyProtocols(t *testing.T) {
	for _, model := range []string{"gemini-3-flash", "claude-sonnet-4-6"} {
		t.Run(model, func(t *testing.T) {
			account := &Account{ID: 41, Platform: PlatformAntigravity, Type: AccountTypeAPIKey, Concurrency: 1,
				Credentials: map[string]any{"api_key": "fixture", "base_url": "https://fixture.invalid"}}
			repo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{41: account}}}
			upstream := &queuedHTTPUpstream{responses: []*http.Response{newJSONResponse(200, "")}}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: &config.Config{}}
			body := []byte(`{"model":"` + model + `","stream":true,"input":[{"role":"user","content":"Reply with OK."}]}`)
			resp, err := svc.SendCodexEvaluation(context.Background(), 41, body, nil)
			require.NoError(t, err)
			resp.Body.Close()
			require.Len(t, upstream.requests, 1)
			req := upstream.requests[0]
			sent, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			if strings.HasPrefix(model, "gemini-") {
				require.Equal(t, "/v1beta/models/"+model+":streamGenerateContent", req.URL.Path)
				require.Equal(t, "fixture", req.Header.Get("x-goog-api-key"))
				require.True(t, gjson.GetBytes(sent, "contents").IsArray())
			} else {
				require.Equal(t, "/antigravity/v1/messages", req.URL.Path)
				require.Equal(t, "fixture", req.Header.Get("x-api-key"))
				require.Equal(t, model, gjson.GetBytes(sent, "model").String())
				require.True(t, gjson.GetBytes(sent, "messages").IsArray())
			}
		})
	}
}

func TestCodexEvalModelsBypassesAccountProjection(t *testing.T) {
	gateway := newCodexModelsAPIKeyTestService(&codexModelsHTTPUpstreamStub{do: func(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		return ordinaryModelsUpstreamResponse(`{"data":[{"id":"upstream-target"},{"id":"unconfigured-model"}]}`), nil
	}})
	account := newCodexModelsAPIKeyTestAccount("https://models.example/v1")
	account.ID = 17
	account.Credentials["model_mapping"] = map[string]any{"configured-alias": "upstream-target"}
	repo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{17: account}}}
	svc := &AccountTestService{accountRepo: repo, openaiGatewayService: gateway}
	models, err := svc.CodexEvalModels(context.Background(), 17)
	require.NoError(t, err)
	require.Len(t, models, 2)
	require.Equal(t, "upstream-target", models[0].ID)
	require.Equal(t, "unconfigured-model", models[1].ID)
	ordinary, err := svc.FetchOpenAIAccountModels(context.Background(), account)
	require.NoError(t, err)
	require.Len(t, ordinary, 1)
	require.Equal(t, "configured-alias", ordinary[0].ID)
}

func TestCodexEvalChatStreamFailures(t *testing.T) {
	for _, failure := range []struct{ name, wire string }{
		{"upstream", `data: {"error":{"message":"actual upstream failure"}}` + "\n\n"},
		{"truncated", ""},
	} {
		t.Run(failure.name, func(t *testing.T) {
			wire := "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":2,\"total_tokens\":11}}\n\n" + failure.wire
			body := io.NopCloser(strings.NewReader(wire))
			stream := &codexChatStream{body: body, reader: bufio.NewReader(body), state: apicompat.NewChatCompletionsToResponsesStreamState("fixture")}
			raw, err := io.ReadAll(stream)
			require.NoError(t, err)
			require.Contains(t, string(raw), `"type":"error"`)
			var message string
			for _, line := range strings.Split(string(raw), "\n") {
				if data, ok := strings.CutPrefix(line, "data: "); ok && gjson.Get(data, "type").String() == "error" {
					message = gjson.Get(data, "message").String()
				}
			}
			require.NotEmpty(t, message)
			if failure.name == "upstream" {
				require.Contains(t, message, "actual upstream failure")
			}
			require.Contains(t, string(raw), `"input_tokens":9`)
			require.NotContains(t, string(raw), "response.completed")
		})
	}
}

func TestCodexEvalOAuthModelNormalization(t *testing.T) {
	for _, tc := range []struct {
		name, lite, wantModel string
	}{
		{name: "native-codex", wantModel: "gpt-5.4"},
		{name: "responses-lite", lite: "true", wantModel: "gpt-5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := &Account{
				ID: 53, Name: "codex-oauth", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Concurrency: 1,
				Credentials: map[string]any{"access_token": "fixture-oauth-token", "model_mapping": map[string]any{"gpt-5": "configured-model"}},
			}
			repo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{53: account}}}
			upstream := &queuedHTTPUpstream{responses: []*http.Response{newJSONResponse(200, "")}}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: &config.Config{}}
			body := []byte(`{"model":"gpt-5","stream":true,"input":[{"role":"user","content":"Reply with OK."}]}`)
			headers := http.Header{}
			if tc.lite != "" {
				headers.Set("X-Openai-Internal-Codex-Responses-Lite", tc.lite)
			}
			resp, err := svc.SendCodexEvaluation(context.Background(), 53, body, headers)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			require.Len(t, upstream.requests, 1)
			req := upstream.requests[0]
			require.Equal(t, "https://chatgpt.com/backend-api/codex/responses", req.URL.String())
			require.Equal(t, "Bearer fixture-oauth-token", req.Header.Get("Authorization"))
			sent, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.Equal(t, tc.wantModel, gjson.GetBytes(sent, "model").String())
			require.False(t, gjson.GetBytes(sent, "store").Bool())
			if tc.lite == "true" {
				require.Equal(t, "true", req.Header.Get("X-Openai-Internal-Codex-Responses-Lite"))
				require.False(t, gjson.GetBytes(sent, "instructions").Exists())
				require.Equal(t, "Reply with OK.", gjson.GetBytes(sent, "input.0.content").String())
			} else {
				require.NotEmpty(t, gjson.GetBytes(sent, "instructions").String())
				require.Equal(t, "input_text", gjson.GetBytes(sent, "input.0.content.0.type").String())
			}
		})
	}
}

func TestCodexEvalMultiProviderSendersAndSIWC(t *testing.T) {
	body := []byte(`{"model":"requested-model","stream":true,"instructions":"system prompt","input":[{"role":"user","content":[{"type":"input_text","text":"solve 21"}]}],"reasoning":{"effort":"low"}}`)

	t.Run("anthropic-apikey", func(t *testing.T) {
		account := &Account{
			ID: 31, Name: "claude-key", Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Concurrency: 1,
			Credentials: map[string]any{"api_key": "sk-ant-fixture", "base_url": "https://api.anthropic.com", "model_mapping": map[string]any{"claude-3-7-sonnet": "claude-3-7-sonnet-20250219"}},
		}
		repo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{31: account}}}
		sse := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":12}}}\n\n" +
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"let me think\"}}\n\n" +
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"21\"}}\n\n" +
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":5}}\n\n" +
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
		upstream := &queuedHTTPUpstream{responses: []*http.Response{newJSONResponse(200, sse)}}
		svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: &config.Config{}}
		models, err := svc.CodexEvalModels(context.Background(), 31)
		require.NoError(t, err)
		require.NotEmpty(t, models)
		resp, err := svc.SendCodexEvaluation(context.Background(), 31, body, nil)
		require.NoError(t, err)
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Contains(t, string(raw), "response.reasoning_summary_text.delta")
		require.Contains(t, string(raw), "response.output_text.delta")
		require.Contains(t, string(raw), "response.completed")
		require.Contains(t, string(raw), `"input_tokens":12`)
		require.Len(t, upstream.requests, 1)
		require.Equal(t, "sk-ant-fixture", upstream.requests[0].Header.Get("x-api-key"))
		require.True(t, strings.HasSuffix(upstream.requests[0].URL.Path, "/v1/messages"))
	})

	t.Run("gemini-and-antigravity", func(t *testing.T) {
		for _, platform := range []string{PlatformGemini, PlatformAntigravity} {
			account := &Account{
				ID: 41, Name: "gemini-key", Platform: platform, Type: AccountTypeAPIKey, Concurrency: 1,
				Credentials: map[string]any{"api_key": "AIza-fixture", "base_url": "https://generativelanguage.googleapis.com"},
			}
			repo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{41: account}}}
			sse := "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"thinking...\",\"thought\":true},{\"text\":\"21\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":3,\"thoughtsTokenCount\":2}}\n\n"
			upstream := &queuedHTTPUpstream{responses: []*http.Response{newJSONResponse(200, sse)}}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: &config.Config{}}
			models, err := svc.CodexEvalModels(context.Background(), 41)
			require.NoError(t, err)
			require.NotEmpty(t, models)
			geminiBody := []byte(strings.ReplaceAll(string(body), "requested-model", "gemini-3-flash"))
			resp, err := svc.SendCodexEvaluation(context.Background(), 41, geminiBody, nil)
			require.NoError(t, err)
			raw, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			require.NoError(t, err)
			require.Contains(t, string(raw), "response.completed")
			require.Contains(t, string(raw), "21")
			require.Contains(t, string(raw), `"input_tokens":10`)
			require.Contains(t, string(raw), `"reasoning_tokens":2`)
		}
	})

	t.Run("deepseek-and-grok-platforms", func(t *testing.T) {
		account := &Account{
			ID: 61, Name: "deepseek-key", Platform: PlatformDeepseek, Type: AccountTypeAPIKey, Concurrency: 1,
			Credentials: map[string]any{"api_key": "ds-fixture-key", "base_url": "https://api.deepseek.com", "model_mapping": map[string]any{"deepseek-chat": "deepseek-chat"}},
		}
		repo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{61: account}}}
		sse := "data: {\"id\":\"ds-1\",\"model\":\"deepseek-chat\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"21\"},\"finish_reason\":null}]}\n\ndata: {\"id\":\"ds-1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":6,\"completion_tokens\":1,\"total_tokens\":7}}\n\ndata: [DONE]\n\n"
		upstream := &queuedHTTPUpstream{responses: []*http.Response{
			ordinaryModelsUpstreamResponse(`{"data":[{"id":"deepseek-chat"},{"id":"deepseek-reasoner"}]}`),
			newJSONResponse(200, sse),
		}}
		svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: &config.Config{}}
		name, err := svc.CodexEvalAccount(context.Background(), 61)
		require.NoError(t, err)
		require.Equal(t, "deepseek-key", name)
		models, err := svc.CodexEvalModels(context.Background(), 61)
		require.NoError(t, err)
		require.NotEmpty(t, models)
		resp, err := svc.SendCodexEvaluation(context.Background(), 61, body, nil)
		require.NoError(t, err)
		raw, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.NoError(t, err)
		require.Contains(t, string(raw), "response.completed")
		require.Contains(t, string(raw), "21")
	})

	t.Run("siwc-probe-oauth-and-siwc-token", func(t *testing.T) {
		siwcBody := []byte(`{"model":"gpt-5","store":false,"stream":true,"input":[{"role":"user","content":"Reply with OK."}]}`)
		siwcHeaders := http.Header{"User-Agent": []string{"cpa-siwc-check/0.4.10"}}

		oauthAccount := &Account{
			ID: 51, Name: "codex-oauth", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Concurrency: 1,
			Credentials: map[string]any{"access_token": "oauth-token-123"},
		}
		repo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{51: oauthAccount}}}
		sse := `data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"OK"}]}],"usage":{"input_tokens":5,"output_tokens":1}}}` + "\n\n"
		upstream := &queuedHTTPUpstream{responses: []*http.Response{newJSONResponse(200, sse)}}
		svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: &config.Config{}}
		resp, err := svc.SendCodexEvaluation(context.Background(), 51, siwcBody, siwcHeaders)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Len(t, upstream.requests, 1)
		require.Equal(t, "https://chatgpt.com/backend-api/codex/responses", upstream.requests[0].URL.String())
		require.Equal(t, "Bearer oauth-token-123", upstream.requests[0].Header.Get("Authorization"))
		sentPayload, _ := io.ReadAll(upstream.requests[0].Body)
		require.Equal(t, "gpt-5.4", gjson.GetBytes(sentPayload, "model").String())
		require.Contains(t, string(sentPayload), `"instructions":`)
		require.Contains(t, string(sentPayload), `"type":"input_text"`)

		siwcBoundAccount := &Account{
			ID: 52, Name: "codex-siwc-bound", Platform: PlatformOpenAI, Type: AccountTypeOAuth, Concurrency: 1,
			Credentials: map[string]any{
				"access_token": "oauth-token-123",
				"siwc":         map[string]any{"access_token": "siwc-token-xyz"},
			},
		}
		repo2 := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{52: siwcBoundAccount}}}
		upstream2 := &queuedHTTPUpstream{responses: []*http.Response{newJSONResponse(200, sse)}}
		svc2 := &AccountTestService{accountRepo: repo2, httpUpstream: upstream2, cfg: &config.Config{}}
		resp2, err := svc2.SendCodexEvaluation(context.Background(), 52, siwcBody, siwcHeaders)
		require.NoError(t, err)
		_ = resp2.Body.Close()
		require.Len(t, upstream2.requests, 1)
		require.Equal(t, "https://api.openai.com/v1/responses", upstream2.requests[0].URL.String())
		require.Equal(t, "Bearer siwc-token-xyz", upstream2.requests[0].Header.Get("Authorization"))
		require.Equal(t, "cpa-siwc-check/0.4.10", upstream2.requests[0].Header.Get("User-Agent"))
		boundPayload, err := io.ReadAll(upstream2.requests[0].Body)
		require.NoError(t, err)
		require.Equal(t, "gpt-5", gjson.GetBytes(boundPayload, "model").String())
		require.False(t, gjson.GetBytes(boundPayload, "instructions").Exists())
		require.Equal(t, "Reply with OK.", gjson.GetBytes(boundPayload, "input.0.content").String())
	})
}

func TestCodexEvalMultiProtocolEndpointsAndOllamaCloudFallback(t *testing.T) {
	body := []byte(`{"model":"qwen3-coder:480b","stream":true,"store":true,"previous_response_id":"resp_prev","input":[{"role":"user","content":"Reply with OK."}]}`)
	anthropicSSE := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":5}}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"OK\"}}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":1}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	responsesSSE := `data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"OK"}]}],"usage":{"input_tokens":5,"output_tokens":1}}}` + "\n\n"

	t.Run("ollama-cloud-anthropic-default-no-beta-and-bearer-auth", func(t *testing.T) {
		account := &Account{
			ID: 71, Name: "ollama-anthropic", Platform: PlatformOllamaCloud, Type: AccountTypeAPIKey, Concurrency: 1,
			Credentials: map[string]any{"api_key": "ollama-fixture-key", "api_protocol": APIProtocolAnthropic},
		}
		repo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{71: account}}}
		upstream := &queuedHTTPUpstream{responses: []*http.Response{newJSONResponse(200, anthropicSSE)}}
		svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: &config.Config{}}
		resp, err := svc.SendCodexEvaluation(context.Background(), 71, body, nil)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.Len(t, upstream.requests, 1)
		req := upstream.requests[0]
		require.Equal(t, "https://ollama.com/v1/messages", req.URL.String())
		require.Empty(t, req.URL.RawQuery)
		require.Equal(t, "Bearer ollama-fixture-key", req.Header.Get("Authorization"))
		require.Empty(t, req.Header.Get("x-api-key"))
	})

	t.Run("ollama-cloud-anthropic-custom-v1-base-avoids-double-v1", func(t *testing.T) {
		account := &Account{
			ID: 72, Name: "ollama-anthropic-custom", Platform: PlatformOllamaCloud, Type: AccountTypeAPIKey, Concurrency: 1,
			Credentials: map[string]any{"api_key": "ollama-fixture-key", "api_protocol": APIProtocolAnthropic, "base_url": "https://ollama-relay.example/v1"},
		}
		repo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{72: account}}}
		upstream := &queuedHTTPUpstream{responses: []*http.Response{newJSONResponse(200, anthropicSSE)}}
		svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: &config.Config{}}
		resp, err := svc.SendCodexEvaluation(context.Background(), 72, body, nil)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.Len(t, upstream.requests, 1)
		require.Equal(t, "https://ollama-relay.example/v1/messages", upstream.requests[0].URL.String())
	})

	t.Run("deepseek-anthropic-empty-base-uses-provider-endpoint", func(t *testing.T) {
		account := &Account{
			ID: 73, Name: "deepseek-anthropic", Platform: PlatformDeepseek, Type: AccountTypeAPIKey, Concurrency: 1,
			Credentials: map[string]any{"api_key": "ds-fixture-key", "api_protocol": APIProtocolAnthropic},
		}
		repo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{73: account}}}
		upstream := &queuedHTTPUpstream{responses: []*http.Response{newJSONResponse(200, anthropicSSE)}}
		svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: &config.Config{}}
		resp, err := svc.SendCodexEvaluation(context.Background(), 73, body, nil)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.Len(t, upstream.requests, 1)
		require.Equal(t, DefaultDeepseekAnthropicBaseURL+"/v1/messages", upstream.requests[0].URL.String())
		require.Empty(t, upstream.requests[0].URL.RawQuery)
	})

	t.Run("non-anthropic-empty-base-never-leaks-to-api-anthropic", func(t *testing.T) {
		account := &Account{
			ID: 74, Name: "ag-missing-base", Platform: PlatformAntigravity, Type: AccountTypeAPIKey, Concurrency: 1,
			Credentials: map[string]any{"api_key": "ag-secret-key"},
		}
		repo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{74: account}}}
		upstream := &queuedHTTPUpstream{}
		svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: &config.Config{}}
		for _, model := range []string{"claude-sonnet-4-6", "gemini-3-flash"} {
			reqBody := []byte(`{"model":"` + model + `","stream":true,"input":[{"role":"user","content":"Reply with OK."}]}`)
			_, err := svc.SendCodexEvaluation(context.Background(), 74, reqBody, nil)
			require.Error(t, err, model)
			require.Empty(t, account.Credentials["base_url"])
			require.Empty(t, upstream.requests, model)
		}
	})

	t.Run("adaptive-responses-uses-cn-responses-base-and-stateless-normalization", func(t *testing.T) {
		account := &Account{
			ID: 75, Name: "ollama-adaptive", Platform: PlatformOllamaCloud, Type: AccountTypeAPIKey, Concurrency: 1,
			Credentials: map[string]any{
				"api_key":      "ollama-fixture-key",
				"api_protocol": APIProtocolAdaptive,
				"api_base_urls": map[string]any{
					APIProtocolChatCompletions: "https://chat-only.example/v1",
					APIProtocolResponses:       "https://responses-native.example/v1",
				},
			},
		}
		repo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{75: account}}}
		upstream := &queuedHTTPUpstream{responses: []*http.Response{newJSONResponse(200, responsesSSE)}}
		svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: &config.Config{}}
		resp, err := svc.SendCodexEvaluation(context.Background(), 75, body, nil)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.Len(t, upstream.requests, 1)
		req := upstream.requests[0]
		require.Equal(t, "https://responses-native.example/v1/responses", req.URL.String())
		sent, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.False(t, gjson.GetBytes(sent, "store").Bool())
		require.False(t, gjson.GetBytes(sent, "previous_response_id").Exists())
	})

	t.Run("ollama-cloud-models-fallback-uses-allowed-and-default-catalog", func(t *testing.T) {
		withAllowed := &Account{
			ID: 76, Name: "ollama-allowed", Platform: PlatformOllamaCloud, Type: AccountTypeAPIKey, Concurrency: 1,
			Credentials: map[string]any{"api_key": "ollama-fixture-key"},
			Extra:       map[string]any{"allowed_models": []any{"qwen3-coder:480b", "gpt-oss:120b"}},
		}
		withoutAllowed := &Account{
			ID: 77, Name: "ollama-default", Platform: PlatformOllamaCloud, Type: AccountTypeAPIKey, Concurrency: 1,
			Credentials: map[string]any{"api_key": "ollama-fixture-key"},
		}
		repo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{
			accountsByID: map[int64]*Account{76: withAllowed, 77: withoutAllowed},
		}}
		svc := &AccountTestService{accountRepo: repo, cfg: &config.Config{}}

		allowedModels, err := svc.CodexEvalModels(context.Background(), 76)
		require.NoError(t, err)
		allowedIDs := make([]string, 0, len(allowedModels))
		for _, m := range allowedModels {
			allowedIDs = append(allowedIDs, m.ID)
		}
		require.Equal(t, []string{"qwen3-coder:480b", "gpt-oss:120b"}, allowedIDs)

		defaultModels, err := svc.CodexEvalModels(context.Background(), 77)
		require.NoError(t, err)
		defaultIDs := make([]string, 0, len(defaultModels))
		for _, m := range defaultModels {
			defaultIDs = append(defaultIDs, m.ID)
		}
		require.Equal(t, []string{
			"nemotron-3-super", "glm-5.3", "gpt-oss:120b", "glm-5.3-flash", "kimi-k2.6", "kimi-k3",
			"deepseek-v4.1-flash", "minimax-m2.7", "mistral-large-3:675b", "glm-5.1", "glm-5.2",
			"gpt-oss:20b", "qwen3.5:397b", "kimi-k2.7-code", "nemotron-3-nano:30b", "minimax-m3",
			"gemma4:31b", "nemotron-3-ultra", "deepseek-v4-flash:0731", "deepseek-v4-pro:0813",
		}, defaultIDs)
	})

	t.Run("non-openai-empty-base-never-leaks-to-api-openai", func(t *testing.T) {
		for i, platform := range []string{PlatformGrok, PlatformTypeSafe} {
			id := int64(78 + i)
			account := &Account{
				ID: id, Name: platform + "-missing-base", Platform: platform, Type: AccountTypeAPIKey, Concurrency: 1,
				Credentials: map[string]any{"api_key": platform + "-secret-key"},
			}
			repo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{id: account}}}
			upstream := &queuedHTTPUpstream{}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: &config.Config{}}
			_, err := svc.SendCodexEvaluation(context.Background(), id, body, nil)
			require.Error(t, err, platform)
			require.Empty(t, account.Credentials["base_url"])
			require.Empty(t, upstream.requests, platform)
		}
	})
}

func TestCodexEvalOfficialVsRelayHeadersAndSIWCStateGate(t *testing.T) {
	turnBody := []byte(`{
		"model":"gpt-5.4",
		"stream":true,
		"tool_choice":"auto",
		"parallel_tool_calls":false,
		"store":false,
		"include":["reasoning.encrypted_content"],
		"prompt_cache_key":"01a152e2-654d-7e50-8c11-f55f17d42b98",
		"text":{"verbosity":"low"},
		"reasoning":{"effort":"low","summary":"auto","context":"all_turns"},
		"stream_options":{"reasoning_summary_delivery":"sequential_cutoff"},
		"client_metadata":{"originator":"codex-tui","thread_id":"01a152e2-654d-7e50-8c11-f55f17d42b98","turn_id":"turn-1","x-codex-turn-metadata":"{\"history_initialization\":\"new\",\"workspace_kind\":\"projectless\"}"},
		"input":[
			{"type":"additional_tools","id":"at_1","role":"developer","tools":[{"type":"function","name":"exec_command","parameters":{"type":"object"}}]},
			{"type":"message","id":"msg_1","role":"developer","content":[{"type":"input_text","text":"base instructions"}],"internal_chat_message_metadata_passthrough":{"turn_id":"","create_time":0,"content_item_kinds":["model.base_instructions"]}},
			{"type":"message","id":"msg_2","role":"developer","content":[{"type":"input_text","text":"Challenge instruction."},{"type":"input_text","text":"context"}],"internal_chat_message_metadata_passthrough":{"turn_id":"turn-1","create_time":1,"content_item_kinds":["generic.developer_instructions","model.context"]}},
			{"type":"message","id":"msg_3","role":"user","content":[{"type":"input_text","text":"Explain input_audio."}],"internal_chat_message_metadata_passthrough":{"turn_id":"turn-1","create_time":1,"content_item_kinds":["user.text"],"content_item_metadata":[{"provenance":{"type":"user"}}]}}
		]
	}`)
	callerHeaders := http.Header{
		"Accept":                                 {"text/event-stream"},
		"Content-Type":                           {"application/json"},
		"Originator":                             {"codex-tui"},
		"User-Agent":                             {"codex-tui/0.180.0 (Debian 13.0.0; x86_64) xterm-ghostty (codex-tui; 0.180.0)"},
		"Session-Id":                             {"01a152e2-654d-7e50-8c11-f55f17d42b98"},
		"Thread-Id":                              {"01a152e2-654d-7e50-8c11-f55f17d42b98"},
		"X-Client-Request-Id":                    {"01a152e2-654d-7e50-8c11-f55f17d42b98"},
		"X-Codex-Window-Id":                      {"01a152e2-654d-7e50-8c11-f55f17d42b98:0"},
		"X-Codex-Turn-Metadata":                  {`{"history_initialization":"new","workspace_kind":"projectless"}`},
		"X-Codex-Exclude":                        {"tools,usage.attribution"},
		"X-Codex-Exclude-Stream-Fields":          {"delta.sequence_number,reasoning.added.encrypted_content"},
		"X-Codex-Beta-Features":                  {"remote_compaction_v2"},
		"X-Openai-Internal-Codex-Responses-Lite": {"true"},
	}
	responsesSSE := `data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"21"}]}],"usage":{"input_tokens":8,"output_tokens":2}}}` + "\n\n"
	chatSSE := "data: {\"id\":\"c1\",\"model\":\"gpt-5.4\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"21\"},\"finish_reason\":null}]}\n\ndata: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":8,\"completion_tokens\":2,\"total_tokens\":10}}\n\ndata: [DONE]\n\n"
	anthropicSSE := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":8}}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"21\"}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":2}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

	for _, tc := range []struct {
		name               string
		baseURL            string
		chat               bool
		userAgent          string
		overrides          map[string]any
		wantOfficial       bool
		wantUA             string
		wantOverrideHeader string
	}{
		{name: "official-default-empty-responses", baseURL: "", wantOfficial: true},
		{name: "official-explicit-responses", baseURL: "https://api.openai.com", wantOfficial: true},
		{name: "official-port-443-responses", baseURL: "https://api.openai.com:443", wantOfficial: true},
		{name: "official-uppercase-dot-chat", baseURL: "HTTPS://API.OPENAI.COM.", chat: true, wantOfficial: true},
		{name: "official-explicit-ua-and-overrides", baseURL: "https://api.openai.com", userAgent: "account-ua/1.0", overrides: map[string]any{"user-agent": "override-ua/2.0", "x-custom": "yes"}, wantOfficial: true, wantUA: "override-ua/2.0", wantOverrideHeader: "yes"},
		{name: "official-explicit-ua-without-override", baseURL: "https://api.openai.com", userAgent: "account-ua/1.0", wantOfficial: true, wantUA: "account-ua/1.0"},
		{name: "lookalike-openai-host-keeps-codex", baseURL: "https://api.openai.com.evil.example", wantOfficial: false, wantUA: callerHeaders.Get("User-Agent")},
		{name: "relay-responses-keeps-codex", baseURL: "https://relay.example.com/v1", wantOfficial: false, wantUA: callerHeaders.Get("User-Agent")},
		{name: "relay-chat-keeps-codex", baseURL: "https://relay.example.com/v1", chat: true, wantOfficial: false, wantUA: callerHeaders.Get("User-Agent")},
	} {
		t.Run("openai-"+tc.name, func(t *testing.T) {
			creds := map[string]any{"api_key": "sk-openai-fixture"}
			if tc.baseURL != "" {
				creds["base_url"] = tc.baseURL
			}
			if tc.userAgent != "" {
				creds["user_agent"] = tc.userAgent
			}
			if tc.overrides != nil {
				creds["header_override_enabled"] = true
				creds["header_overrides"] = tc.overrides
			}
			account := &Account{
				ID: 101, Name: tc.name, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Concurrency: 1,
				Credentials: creds,
				Extra:       map[string]any{"openai_responses_supported": !tc.chat},
			}
			wire := responsesSSE
			if tc.chat {
				wire = chatSSE
			}
			repo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{101: account}}}
			upstream := &queuedHTTPUpstream{responses: []*http.Response{newJSONResponse(200, wire)}}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: &config.Config{}}

			resp, err := svc.SendCodexEvaluation(context.Background(), 101, turnBody, callerHeaders)
			require.NoError(t, err)
			out, err := io.ReadAll(resp.Body)
			require.NoError(t, resp.Body.Close())
			require.NoError(t, err)
			require.Contains(t, string(out), "response.completed")
			require.Len(t, upstream.requests, 1)

			req := upstream.requests[0]
			sent, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.Equal(t, "Bearer sk-openai-fixture", req.Header.Get("Authorization"))
			require.Equal(t, "application/json", req.Header.Get("Content-Type"))
			require.Equal(t, "text/event-stream", req.Header.Get("Accept"))
			require.Equal(t, tc.wantUA, req.Header.Get("User-Agent"))
			if tc.wantOverrideHeader != "" {
				require.Equal(t, []string{tc.wantOverrideHeader}, req.Header["x-custom"])
			}
			if tc.wantOfficial {
				for _, forbidden := range []string{"Originator", "Session-Id", "Thread-Id", "X-Client-Request-Id", "X-Codex-Window-Id", "X-Codex-Turn-Metadata", "X-Codex-Beta-Features", "X-Openai-Internal-Codex-Responses-Lite", "X-Codex-Exclude", "X-Codex-Exclude-Stream-Fields", "OpenAI-Beta", "Version"} {
					require.Empty(t, req.Header.Get(forbidden), "unexpected Codex header %s", forbidden)
				}
			} else {
				require.Equal(t, "codex-tui", req.Header.Get("Originator"))
				require.Equal(t, "01a152e2-654d-7e50-8c11-f55f17d42b98", req.Header.Get("Session-Id"))
				require.Equal(t, "tools,usage.attribution", req.Header.Get("X-Codex-Exclude"))
				require.Equal(t, "delta.sequence_number,reasoning.added.encrypted_content", req.Header.Get("X-Codex-Exclude-Stream-Fields"))
			}
			if !tc.chat {
				require.Equal(t, "additional_tools", gjson.GetBytes(sent, "input.0.type").String())
				require.Equal(t, "Challenge instruction.", gjson.GetBytes(sent, "input.2.content.0.text").String())
				require.Equal(t, "generic.developer_instructions", gjson.GetBytes(sent, "input.2.internal_chat_message_metadata_passthrough.content_item_kinds.0").String())
				require.Equal(t, "turn-1", gjson.GetBytes(sent, "client_metadata.turn_id").String())
				require.Equal(t, "sequential_cutoff", gjson.GetBytes(sent, "stream_options.reasoning_summary_delivery").String())
				require.Equal(t, "user", gjson.GetBytes(sent, "input.3.internal_chat_message_metadata_passthrough.content_item_metadata.0.provenance.type").String())
			} else {
				require.Contains(t, string(sent), "input_audio")
				require.Contains(t, string(sent), "Challenge instruction.")
				require.Contains(t, string(sent), "exec_command")
			}
		})
	}

	for _, tc := range []struct {
		name         string
		platform     string
		accountType  string
		creds        map[string]any
		wantStandard bool
		wantUA       string
	}{
		{name: "official-empty-base", accountType: AccountTypeAPIKey, creds: map[string]any{"api_key": "sk-ant-1"}, wantStandard: true},
		{name: "official-explicit", accountType: AccountTypeAPIKey, creds: map[string]any{"api_key": "sk-ant-1", "base_url": "https://api.anthropic.com"}, wantStandard: true},
		{name: "official-port-443-with-override", accountType: AccountTypeAPIKey, creds: map[string]any{"api_key": "sk-ant-1", "base_url": "https://api.anthropic.com:443", "header_override_enabled": true, "header_overrides": map[string]any{"user-agent": "ant-override/1.0", "accept": "text/event-stream"}}, wantStandard: true, wantUA: "ant-override/1.0"},
		{name: "lookalike-anthropic-host", accountType: AccountTypeAPIKey, creds: map[string]any{"api_key": "sk-ant-1", "base_url": "https://api.anthropic.com.evil.example"}, wantStandard: false},
		{name: "custom-relay", accountType: AccountTypeAPIKey, creds: map[string]any{"api_key": "sk-ant-1", "base_url": "https://cc-relay.example.com"}, wantStandard: false},
		{name: "multiprotocol-anthropic-with-empty-base", platform: PlatformDeepseek, accountType: AccountTypeAPIKey, creds: map[string]any{"api_key": "sk-ds-1", "api_protocol": APIProtocolAnthropic}, wantStandard: false},
		{name: "oauth-account", accountType: AccountTypeOAuth, creds: map[string]any{"access_token": "ant-oauth-tok"}, wantStandard: false},
		{name: "setup-token-account", accountType: AccountTypeSetupToken, creds: map[string]any{"access_token": "ant-setup-tok"}, wantStandard: false},
	} {
		t.Run("anthropic-"+tc.name, func(t *testing.T) {
			antBody := []byte(strings.ReplaceAll(string(turnBody), `"gpt-5.4"`, `"claude-sonnet-4-6"`))
			platform := tc.platform
			if platform == "" {
				platform = PlatformAnthropic
			}
			account := &Account{
				ID: 202, Name: tc.name, Platform: platform, Type: tc.accountType, Concurrency: 1,
				Credentials: tc.creds,
			}
			repo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{202: account}}}
			upstream := &queuedHTTPUpstream{responses: []*http.Response{newJSONResponse(200, anthropicSSE)}}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: &config.Config{}}

			resp, err := svc.SendCodexEvaluation(context.Background(), 202, antBody, callerHeaders)
			require.NoError(t, err)
			out, err := io.ReadAll(resp.Body)
			require.NoError(t, resp.Body.Close())
			require.NoError(t, err)
			require.Contains(t, string(out), "response.completed")
			require.Len(t, upstream.requests, 1)

			req := upstream.requests[0]
			require.Equal(t, "application/json", req.Header.Get("Content-Type"))
			require.Equal(t, "text/event-stream", req.Header.Get("Accept"))
			require.Equal(t, "2023-06-01", req.Header.Get("anthropic-version"))
			if tc.wantStandard {
				require.Equal(t, "sk-ant-1", req.Header.Get("x-api-key"))
				require.Empty(t, req.Header.Get("anthropic-beta"))
				require.Empty(t, req.Header.Get("X-App"))
				require.Empty(t, req.Header.Get("X-Stainless-Lang"))
				require.Equal(t, tc.wantUA, req.Header.Get("User-Agent"))
			} else {
				require.NotEmpty(t, req.Header.Get("anthropic-beta"))
				require.Equal(t, claude.DefaultHeaders()["X-App"], req.Header.Get("X-App"))
				require.Contains(t, req.Header.Get("User-Agent"), "claude-cli")
			}
		})
	}

	t.Run("state-mutations-gateway-vs-separate-siwc-and-anthropic", func(t *testing.T) {
		limitBody := `{"error":{"type":"usage_limit_reached","message":"quota hit","resets_in_seconds":60,"plan_type":"plus"}}`
		authBody := `{"error":{"message":"invalid credential"}}`
		siwcPayload := []byte(`{"model":"gpt-5","store":false,"stream":true,"input":[{"role":"user","content":"Reply with OK."}]}`)
		siwcHeaders := http.Header{"User-Agent": {"cpa-siwc-check/0.4.10"}}

		// 1. Official and relay OpenAI accounts mutate parent state on 401 and 429, without broad recovery on 200.
		for _, baseURL := range []string{"https://api.openai.com", "https://relay.example.com/v1"} {
			account := &Account{
				ID: 301, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusError, ErrorMessage: "prior", Concurrency: 1,
				Credentials: map[string]any{"api_key": "sk-gw", "base_url": baseURL},
				Extra:       map[string]any{"openai_responses_supported": true},
			}
			repo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{301: account}}}
			upstream := &queuedHTTPUpstream{responses: []*http.Response{
				newJSONResponse(200, responsesSSE),
				newJSONResponse(401, authBody),
				newJSONResponse(429, limitBody),
			}}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: &config.Config{}}

			okResp, err := svc.SendCodexEvaluation(context.Background(), 301, turnBody, callerHeaders)
			require.NoError(t, err)
			require.NoError(t, okResp.Body.Close())
			require.Zero(t, repo.clearedErrorID, "200 evaluation must not trigger broad recovery")

			r401, err := svc.SendCodexEvaluation(context.Background(), 301, turnBody, callerHeaders)
			require.NoError(t, err)
			b401, _ := io.ReadAll(r401.Body)
			_ = r401.Body.Close()
			require.Equal(t, 401, r401.StatusCode)
			require.Contains(t, string(b401), "invalid credential")
			require.Equal(t, int64(301), repo.setErrorID)

			r429, err := svc.SendCodexEvaluation(context.Background(), 301, turnBody, callerHeaders)
			require.NoError(t, err)
			b429, _ := io.ReadAll(r429.Body)
			_ = r429.Body.Close()
			require.Equal(t, 429, r429.StatusCode)
			require.Contains(t, string(b429), "quota hit")
			require.Equal(t, int64(301), repo.rateLimitedID)
			require.NotNil(t, repo.rateLimitedAt)
		}

		// 2. Separate SIWC credential does NOT mutate parent account on 401 or 429.
		siwcSeparate := &Account{
			ID: 302, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Concurrency: 1,
			Credentials: map[string]any{
				"access_token": "parent-oauth-token",
				"siwc":         map[string]any{"access_token": "distinct-siwc-token"},
			},
		}
		siwcRepo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{302: siwcSeparate}}}
		siwcUpstream := &queuedHTTPUpstream{responses: []*http.Response{
			newJSONResponse(401, authBody),
			newJSONResponse(429, limitBody),
		}}
		siwcSvc := &AccountTestService{accountRepo: siwcRepo, httpUpstream: siwcUpstream, cfg: &config.Config{}}

		s401, err := siwcSvc.SendCodexEvaluation(context.Background(), 302, siwcPayload, siwcHeaders)
		require.NoError(t, err)
		sb401, _ := io.ReadAll(s401.Body)
		_ = s401.Body.Close()
		require.Equal(t, 401, s401.StatusCode)
		require.Contains(t, string(sb401), "invalid credential")
		require.Zero(t, siwcRepo.setErrorID)

		s429, err := siwcSvc.SendCodexEvaluation(context.Background(), 302, siwcPayload, siwcHeaders)
		require.NoError(t, err)
		sb429, _ := io.ReadAll(s429.Body)
		_ = s429.Body.Close()
		require.Equal(t, 429, s429.StatusCode)
		require.Contains(t, string(sb429), "quota hit")
		require.Zero(t, siwcRepo.rateLimitedID)
		require.Empty(t, siwcRepo.bulkUpdatedIDs)

		// 3. SIWC probe using parent's own gateway OAuth token (no separate SIWC token) retains parent 401/429 handling.
		siwcShared := &Account{
			ID: 303, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive, Concurrency: 1,
			Credentials: map[string]any{"access_token": "parent-oauth-token"},
		}
		sharedRepo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{303: siwcShared}}}
		sharedUpstream := &queuedHTTPUpstream{responses: []*http.Response{
			newJSONResponse(401, authBody),
			newJSONResponse(429, limitBody),
		}}
		sharedSvc := &AccountTestService{accountRepo: sharedRepo, httpUpstream: sharedUpstream, cfg: &config.Config{}}
		g401, err := sharedSvc.SendCodexEvaluation(context.Background(), 303, siwcPayload, siwcHeaders)
		require.NoError(t, err)
		_ = g401.Body.Close()
		require.Equal(t, int64(303), sharedRepo.setErrorID)
		g429, err := sharedSvc.SendCodexEvaluation(context.Background(), 303, siwcPayload, siwcHeaders)
		require.NoError(t, err)
		_ = g429.Body.Close()
		require.Equal(t, int64(303), sharedRepo.rateLimitedID)

		// 4. Anthropic 401 and 429 restore body with zero parent state writes.
		antAccount := &Account{
			ID: 304, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
			Credentials: map[string]any{"api_key": "sk-ant-gw", "base_url": "https://api.anthropic.com"},
		}
		antRepo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{304: antAccount}}}
		antUpstream := &queuedHTTPUpstream{responses: []*http.Response{
			newJSONResponse(401, authBody),
			newJSONResponse(429, limitBody),
		}}
		antSvc := &AccountTestService{accountRepo: antRepo, httpUpstream: antUpstream, cfg: &config.Config{}}
		antBody := []byte(strings.ReplaceAll(string(turnBody), `"gpt-5.4"`, `"claude-sonnet-4-6"`))
		for _, wantCode := range []int{401, 429} {
			ar, err := antSvc.SendCodexEvaluation(context.Background(), 304, antBody, callerHeaders)
			require.NoError(t, err)
			ab, _ := io.ReadAll(ar.Body)
			_ = ar.Body.Close()
			require.Equal(t, wantCode, ar.StatusCode)
			require.NotEmpty(t, ab)
		}
		require.Zero(t, antRepo.setErrorID)
		require.Zero(t, antRepo.rateLimitedID)
	})
}
