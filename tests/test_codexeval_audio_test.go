// sub2api-package: backend/internal/codexeval
package codexeval

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestAudioClip(t *testing.T) {
	wav, err := base64.StdEncoding.DecodeString(audioClip)
	if err != nil || len(wav) < 44 {
		t.Fatalf("WAV: %d bytes, %v", len(wav), err)
	}
	le := binary.LittleEndian
	if string(wav[:4]) != "RIFF" || string(wav[8:16]) != "WAVEfmt " || string(wav[36:40]) != "data" ||
		int(le.Uint32(wav[4:])) != len(wav)-8 || int(le.Uint32(wav[40:])) != len(wav)-44 ||
		le.Uint32(wav[16:]) != 16 || le.Uint16(wav[20:]) != 1 || le.Uint16(wav[22:]) != 1 ||
		le.Uint32(wav[24:]) != 8000 || le.Uint32(wav[28:]) != 16000 || le.Uint16(wav[32:]) != 2 || le.Uint16(wav[34:]) != 16 {
		t.Fatalf("Invalid PCM header: %x", wav[:44])
	}
	// Count the positive zero crossings in each 150 ms window.
	var sequence strings.Builder
	samples := wav[44:]
	const window = 1200 * 2
	if len(samples) != 34*window {
		t.Fatalf("PCM length: %d", len(samples))
	}
	for offset := 0; offset < len(samples); offset += window {
		crossings := 0
		for i := offset + 2; i < offset+window; i += 2 {
			if int16(le.Uint16(samples[i-2:])) <= 0 && int16(le.Uint16(samples[i:])) > 0 {
				crossings++
			}
		}
		switch crossings {
		case 0:
			sequence.WriteByte('-')
		case 132: // 880 Hz
			sequence.WriteByte('+')
		default:
			t.Fatalf("Window %d: %d crossings", offset/window, crossings)
		}
	}
	if got := sequence.String(); got != "--++++--+--++++--++++--+--++++----" {
		t.Fatalf("Unexpected tone sequence: %s", got)
	}
}

func TestAudioResponsesTurn(t *testing.T) {
	resetInspectionTestState(t)
	calls := 0
	Initialize(t.TempDir(), func(ctx context.Context, id int64, body []byte, headers http.Header) (*http.Response, error) {
		calls++
		var wire struct {
			Model string
			Input []struct {
				Role     string
				Content  []map[string]string
				Metadata struct {
					Kinds []string `json:"content_item_kinds"`
					Parts []struct {
						Provenance struct{ Type string }
					} `json:"content_item_metadata"`
				} `json:"internal_chat_message_metadata_passthrough"`
			}
		}
		if err := json.Unmarshal(body, &wire); err != nil {
			t.Fatal(err)
		}
		if id != 7 || wire.Model != "gpt-6.3-astra" || len(wire.Input) != 7 || headers.Get("X-Openai-Internal-Codex-Responses-Lite") != "true" {
			t.Fatalf("account=%d model=%q input=%d", id, wire.Model, len(wire.Input))
		}
		user := wire.Input[6]
		if user.Role != "user" || len(user.Content) != 2 || user.Content[0]["type"] != "input_text" || user.Content[0]["text"] == "" ||
			!reflect.DeepEqual(user.Content[1], map[string]string{"type": "input_audio", "audio_url": "data:audio/wav;base64," + audioClip}) ||
			!reflect.DeepEqual(user.Metadata.Kinds, []string{"user.text", "user.audio"}) || len(user.Metadata.Parts) != 2 ||
			user.Metadata.Parts[0].Provenance.Type != "user" || user.Metadata.Parts[1].Provenance.Type != "user" {
			t.Fatal("Invalid user text, audio, or provenance.")
		}
		return modelTestResponse("  LSLLSL\n", 200), nil
	}, nil)
	auth := credential{ID: "7", Target: Target{1, 7}, Name: "audio", runID: "run", ctx: t.Context()}
	r := evaluateAudio(auth, "gpt-6.3-astra")
	if calls != 1 || r.Status != "heard" || r.Error != "" || r.Answer != "LSLLSL" || r.Info != auth.info() ||
		r.InputTokens != 2 || r.OutputTokens != 3 || r.ReasoningTokens != 1 {
		t.Fatalf("calls=%d record=%+v", calls, r)
	}
}

func TestAudioOutcomes(t *testing.T) {
	resetInspectionTestState(t)
	const rejection = `{"error":{"message":"Audio input is not supported by this model."}}`
	for _, tc := range []struct {
		name, status, answer string
		code                 int
		body                 string
	}{
		{"miscount", "heard", "LLS", 200, ""},
		{"no audio", "unheard", "NO_AUDIO", 200, ""},
		{"other text", "unheard", "LS S", 200, ""},
		{"unsupported HTTP", "unsupported", "", 400, rejection},
		{"unsupported SSE", "unsupported", "", 200, `data: {"type":"error",` + rejection[1:]},
		{"failed response", "unsupported", "", 200, `data: {"type":"response.failed","response":` + rejection + "}"},
		{"invalid request", "failed", "", 400, `{"error":{"code":"invalid_value"}}`},
		{"retryable HTTP", "failed", "", 503, "busy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			Initialize(t.TempDir(), func(context.Context, int64, []byte, http.Header) (*http.Response, error) {
				calls++
				if tc.body == "" {
					return modelTestResponse(tc.answer, tc.code), nil
				}
				return &http.Response{StatusCode: tc.code, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			}, nil)
			r := evaluateAudio(credential{ID: "7", ctx: t.Context()}, "gpt-6.3-astra")
			if calls != 1 || r.Status != tc.status || r.Answer != tc.answer || (r.Error != "") != (tc.status == "failed") {
				t.Fatalf("calls=%d record=%+v", calls, r)
			}
		})
	}
}

func TestAudioTimeout(t *testing.T) {
	resetInspectionTestState(t)
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		Initialize(t.TempDir(), func(ctx context.Context, _ int64, _ []byte, _ http.Header) (*http.Response, error) {
			calls++
			<-ctx.Done()
			return nil, ctx.Err()
		}, nil)
		r := evaluateAudio(credential{ID: "7", ctx: t.Context()}, "gpt-6.3-astra")
		if calls != 1 || r.Status != "failed" || r.Error == "" || r.DurationMS != (3*time.Minute).Milliseconds() {
			t.Fatalf("calls=%d record=%+v", calls, r)
		}
	})
}

func TestAudioAdmissionAndCancellation(t *testing.T) {
	resetInspectionTestState(t)
	started := make(chan struct{})
	Initialize(t.TempDir(), func(ctx context.Context, _ int64, _ []byte, _ http.Header) (*http.Response, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}, func(context.Context, int64) (string, error) { return "audio", nil })
	req := StartRequest{Type: "audio", Targets: []Target{{1, 7}}}
	for _, model := range []string{" ", "alias\nmodel"} {
		req.Model = model
		if _, err := Start(t.Context(), req); err == nil {
			t.Fatalf("Accepted invalid model %q", model)
		}
	}
	req.Model = "gpt-6.3-astra(high)"
	summary, err := Start(t.Context(), req)
	if err != nil || len(summary.Started) != 1 {
		t.Fatalf("start: %+v %v", summary, err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("The audio request did not start.")
	}
	active := evaluationState(t).Active
	if len(active) != 1 || active[0].Type != "audio" || active[0].Status != "running" || active[0].Progress != nil {
		t.Fatalf("active: %+v", active)
	}
	busy, err := Start(t.Context(), StartRequest{Type: "siwc", Targets: []Target{{2, 7}}})
	if err != nil || len(busy.Busy) != 1 || !Cancel(summary.Started[0].ID) {
		t.Fatalf("busy: %+v %v", busy, err)
	}
	waitIdle(t)
	if rs := evaluationState(t).Audio["7"]; len(rs) != 1 || rs[0].Status != "cancelled" || rs[0].Error == "" || rs[0].Model != req.Model {
		t.Fatalf("cancel: %+v", rs)
	}
}
