// sub2api-package: backend/internal/codexeval
package codexeval

import (
	"encoding/json"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func TestCodexTurn(t *testing.T) {
	user := textPart("user.text", userProvenance, "q")
	request, headers := codexTurn("auth", "gpt-5.5", "low", "", user)
	var turn codexTurnMetadata
	if err := json.Unmarshal([]byte(request.ClientMetadata.TurnMetadata), &turn); err != nil {
		t.Fatal(err)
	}
	if turn.HistoryInitialization != "new" || turn.WorkspaceKind != "projectless" ||
		headers.Get("User-Agent") != "codex-tui/0.180.0 (Debian 13.0.0; x86_64) xterm-ghostty (codex-tui; 0.180.0)" ||
		headers.Get("X-Codex-Exclude") != "tools,usage.attribution" ||
		headers.Get("X-Codex-Exclude-Stream-Fields") != "delta.sequence_number,reasoning.added.encrypted_content" {
		t.Fatalf("request identity: %+v %v", turn, headers)
	}
	thread, metadata := request.PromptCacheKey, request.ClientMetadata
	if headers.Get("Session-Id") != thread || headers.Get("Thread-Id") != thread || metadata.ThreadID != thread ||
		headers.Get("X-Codex-Turn-Metadata") != metadata.TurnMetadata || request.Input[len(request.Input)-1].Content[0].Text != "q" {
		t.Fatalf("inconsistent turn: headers = %v, metadata = %+v", headers, metadata)
	}
	v7 := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	if !v7.MatchString(thread) || !v7.MatchString(turn.TurnID) || turn.TurnID != metadata.TurnID || thread == turn.TurnID {
		t.Fatalf("thread %s, turn %s", thread, turn.TurnID)
	}
	seen := map[string]bool{}
	for i, item := range request.Input {
		prefix := "msg_"
		if i == 0 {
			prefix = "at_"
		}
		id, ok := strings.CutPrefix(item.ID, prefix)
		if !ok || !v7.MatchString(id) || seen[id] {
			t.Fatalf("item %d: invalid or duplicate ID %q", i, item.ID)
		}
		seen[id] = true
	}
	again, _ := codexTurn("auth", "gpt-5.5", "low", "", user)
	other, _ := codexTurn("other", "gpt-5.5", "low", "", user)
	if again.PromptCacheKey == thread || again.ClientMetadata.InstallationID != metadata.InstallationID || other.ClientMetadata.InstallationID == metadata.InstallationID {
		t.Fatal("each turn needs a new thread on its credential's stable installation")
	}
}

func TestCodexTurnDeveloperInstructions(t *testing.T) {
	user := textPart("user.text", userProvenance, "q")
	plain, _ := codexTurn("auth", "gpt-5.5", "", "", user)
	instructed, _ := codexTurn("auth", "gpt-5.5", "", "Answer directly.", user)
	if base := instructed.Input[1]; base.Metadata.ContentItemKinds[0] != "model.base_instructions" || !reflect.DeepEqual(base.Content, plain.Input[1].Content) {
		t.Fatal("The base instructions changed.")
	}
	context, first := plain.Input[2], instructed.Input[2]
	if len(instructed.Input) != len(plain.Input) || first.Content[0].Text != "Answer directly." || first.Metadata.ContentItemKinds[0] != "generic.developer_instructions" ||
		!reflect.DeepEqual(first.Content[1:], context.Content) || !reflect.DeepEqual(first.Metadata.ContentItemKinds[1:], context.Metadata.ContentItemKinds) ||
		!reflect.DeepEqual(first.Metadata.ContentItemMetadata[1:], context.Metadata.ContentItemMetadata) {
		t.Fatalf("developer instructions must lead the first context message: %+v", first)
	}
}

func TestCodexTurnUnmodifiedWireShape(t *testing.T) {
	req, headers := codexTurn("auth-shape", "gpt-5.4", "medium", "Challenge instruction.", textPart("user.text", userProvenance, "Solve 21."))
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
	provenance := [][]string{nil, {"harness"}, {"developer_instructions", "skills", "harness", "tool"}, {"tool"}, {"tool"}, {"harness"}, {"user"}}
	for i := 1; i < len(input); i++ {
		msg, _ := input[i].(map[string]any)
		meta, _ := msg["internal_chat_message_metadata_passthrough"].(map[string]any)
		parts, _ := meta["content_item_metadata"].([]any)
		kinds, _ := meta["content_item_kinds"].([]any)
		content, _ := msg["content"].([]any)
		created, _ := meta["create_time"].(float64)
		if msg["type"] != "message" || msg["id"] != req.Input[i].ID || meta["turn_id"] != req.ClientMetadata.TurnID || created <= 0 ||
			len(parts) != len(provenance[i]) || len(kinds) != len(parts) || len(content) != len(parts) {
			t.Fatalf("message %d: invalid metadata %+v", i, meta)
		}
		for j, part := range parts {
			fields, _ := part.(map[string]any)
			source, _ := fields["provenance"].(map[string]any)
			if source["type"] != provenance[i][j] {
				t.Fatalf("message %d part %d: provenance %v", i, j, source)
			}
		}
	}
	client, _ := wire["client_metadata"].(map[string]any)
	if client["originator"] != "codex-tui" || !reflect.DeepEqual(wire["stream_options"], map[string]any{"reasoning_summary_delivery": "sequential_cutoff"}) ||
		!reflect.DeepEqual(wire["reasoning"], map[string]any{"effort": "medium", "summary": "auto", "context": "all_turns"}) {
		t.Fatal("Invalid client, stream, or reasoning metadata.")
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
