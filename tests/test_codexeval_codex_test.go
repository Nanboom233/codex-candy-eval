// sub2api-package: backend/internal/codexeval
package codexeval

import (
	"encoding/hex"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestCodexPrefixMatchesCapturedThread(t *testing.T) {
	var thread uuid
	raw, _ := hex.DecodeString(strings.ReplaceAll("01a152e2-654d-7e50-8c11-f55f17d42b98", "-", ""))
	copy(thread[:], raw)
	prefix := codexPrefix(thread)
	if prefix[0].ID != "at_e223b652-6670-5575-bae9-4a24ffc36fb5" || prefix[1].ID != "msg_5610970c-beaa-524d-8bb6-7985bec433b0" {
		t.Fatalf("prefix IDs = %s, %s", prefix[0].ID, prefix[1].ID)
	}
}

func TestCodexTurn(t *testing.T) {
	request, headers := codexTurn("auth", "gpt-5.5", "low", "", "q")
	var turn codexTurnMetadata
	if err := json.Unmarshal([]byte(request.ClientMetadata.TurnMetadata), &turn); err != nil {
		t.Fatal(err)
	}
	if turn.HistoryInitialization != "new" || headers.Get("User-Agent") != "codex-tui/0.163.0 (Debian 13.0.0; x86_64) xterm-ghostty (codex-tui; 0.163.0)" {
		t.Fatalf("request identity: %+v %v", turn, headers)
	}
	thread, metadata := request.PromptCacheKey, request.ClientMetadata
	if headers.Get("Session-Id") != thread || headers.Get("Thread-Id") != thread || metadata.ThreadID != thread ||
		headers.Get("X-Codex-Turn-Metadata") != metadata.TurnMetadata || request.Input[len(request.Input)-1].Content[0].Text != "q" {
		t.Fatalf("inconsistent turn: headers = %v, metadata = %+v", headers, metadata)
	}
	again, _ := codexTurn("auth", "gpt-5.5", "low", "", "q")
	other, _ := codexTurn("other", "gpt-5.5", "low", "", "q")
	if again.PromptCacheKey == thread || again.ClientMetadata.InstallationID != metadata.InstallationID || other.ClientMetadata.InstallationID == metadata.InstallationID {
		t.Fatal("each turn needs a new thread on its credential's stable installation")
	}
}

func TestCodexTurnDeveloperInstructions(t *testing.T) {
	plain, _ := codexTurn("auth", "gpt-5.5", "", "", "q")
	instructed, _ := codexTurn("auth", "gpt-5.5", "", "Answer directly.", "q")
	context, first := plain.Input[2], instructed.Input[2]
	if len(instructed.Input) != len(plain.Input) || first.Content[0].Text != "Answer directly." || first.Metadata.ContentItemKinds[0] != "generic.developer_instructions" ||
		!reflect.DeepEqual(first.Content[1:], context.Content) || !reflect.DeepEqual(first.Metadata.ContentItemKinds[1:], context.Metadata.ContentItemKinds) {
		t.Fatalf("developer instructions must lead the first context message: %+v", first)
	}
}

func TestCodexTurnUnmodifiedWireShape(t *testing.T) {
	req, headers := codexTurn("auth-shape", "gpt-5.4", "medium", "Challenge instruction.", "Solve 21.")
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	input, ok := wire["input"].([]any)
	if !ok || len(input) != 7 {
		t.Fatalf("expected 1 additional_tools + 6 message items, got %d (%T)", len(input), wire["input"])
	}
	firstItem, _ := input[0].(map[string]any)
	if firstItem["type"] != "additional_tools" || firstItem["role"] != "developer" || firstItem["tools"] == nil {
		t.Fatalf("first input item must be additional_tools: %+v", firstItem)
	}
	for i := 1; i < len(input); i++ {
		msg, _ := input[i].(map[string]any)
		if msg["type"] != "message" || !strings.HasPrefix(msg["id"].(string), "msg_") || msg["internal_chat_message_metadata_passthrough"] == nil {
			t.Fatalf("message item %d missing captured Codex fields: %+v", i, msg)
		}
	}
	if wire["model"] != "gpt-5.4" || wire["stream"] != true || wire["store"] != false ||
		wire["tool_choice"] != "auto" || wire["parallel_tool_calls"] != false ||
		wire["prompt_cache_key"] != req.PromptCacheKey || wire["client_metadata"] == nil {
		t.Fatalf("top-level captured fields altered: %+v", wire)
	}
	for _, key := range []string{
		"Accept", "Content-Type", "Originator", "User-Agent", "Session-Id", "Thread-Id",
		"X-Client-Request-Id", "X-Codex-Window-Id", "X-Codex-Turn-Metadata",
		"X-Codex-Beta-Features", "X-Openai-Internal-Codex-Responses-Lite",
	} {
		if headers.Get(key) == "" {
			t.Fatalf("missing caller Codex header %s", key)
		}
	}
}
