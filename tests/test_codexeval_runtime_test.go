// sub2api-package: backend/internal/codexeval
package codexeval

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type evaluationSnapshot struct {
	Active       []run
	Candy        map[string][]candyResult
	Fingerprint  map[string][]fingerprintResult
	Audio        map[string][]audioRecord `json:"audio"`
	Pelican      map[string][]pelicanResult
	SIWC         map[string][]siwcResult
	StorageError string `json:"storage_error"`
}

func evaluationState(t *testing.T) evaluationSnapshot {
	t.Helper()
	raw, err := State()
	if err != nil {
		t.Fatal(err)
	}
	var snapshot evaluationSnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func evaluationRecord[T any](t *testing.T, kind, id string) T {
	t.Helper()
	raw, status := Record(kind, 7, id)
	var result map[string]json.RawMessage
	var record T
	if status != 200 || json.Unmarshal(raw, &result) != nil || json.Unmarshal(result[kind], &record) != nil {
		t.Fatalf("%s record %s: %d %s", kind, id, status, raw)
	}
	return record
}

func waitIdle(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if len(evaluationState(t).Active) == 0 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("workers did not exit")
}

func TestCodexEvalPageVersion(t *testing.T) {
	page := string(Page())
	if !strings.Contains(page, "版本 v0.4.10</span>") || strings.Contains(page, "/*AUDIO_SCRIPT*/") {
		t.Fatal("The embedded page lacks the current version or audio script.")
	}
}

func TestCodexEvalRuntime(t *testing.T) {
	resetInspectionTestState(t)
	started := make(chan struct{})
	block := false
	pelicanAnswer := "<html><svg></svg></html>"
	var fingerprintCalls atomic.Int32
	var resolveCalls, supplierCalls atomic.Int32
	send := func(ctx context.Context, id int64, body []byte, headers http.Header) (*http.Response, error) {
		supplierCalls.Add(1)
		if id != 7 {
			t.Errorf("sent to unexpected account %d", id)
		}
		if block {
			select {
			case started <- struct{}{}:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			<-ctx.Done()
			return nil, ctx.Err()
		}
		var req struct{ Model string }
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, err
		}
		var answer string
		switch req.Model {
		case "fixture-candy":
			answer = "21"
		case "fixture-pelican-orig", "fixture-pelican-all":
			answer = pelicanAnswer
		case "fixture-fp":
			answer = strings.Repeat("42,", 320)
			if fingerprintCalls.Add(1) == 1 {
				answer = "cannot answer"
			}
		case "fixture-siwc":
			answer = "OK"
		case "fixture-audio":
			answer = "LSLLSL"
		default:
			return nil, fmt.Errorf("unexpected model %q", req.Model)
		}
		data, _ := json.Marshal(map[string]any{"type": "response.completed", "response": map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "content": []any{map[string]any{"type": "output_text", "text": answer}}}}, "usage": map[string]int{"input_tokens": 2, "output_tokens": 3}}})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("data: " + string(data) + "\n\n"))}, nil
	}
	Initialize(t.TempDir(), send, func(_ context.Context, id int64) (string, error) {
		resolveCalls.Add(1)
		if id != 7 {
			return "", fmt.Errorf("missing account %d", id)
		}
		return "selected", nil
	})
	for kind, model := range map[string]string{"candy": "fixture-candy", "fingerprint": "fixture-fp", "audio": "fixture-audio", "pelican": "fixture-pelican-orig", "siwc": "fixture-siwc"} {
		request := StartRequest{Type: kind, Targets: []Target{{1, 7}, {1, 7}, {1, 8}}, Model: model, Effort: "none", Runs: 2}
		summary, err := Start(context.Background(), request)
		if err != nil {
			t.Fatal(err)
		}
		if len(summary.Started) != 1 || len(summary.Unavailable) != 1 || len(summary.Busy) != 0 {
			t.Fatalf("bad admission: %+v", summary)
		}
		waitIdle(t)
	}
	state := evaluationState(t)
	candy := state.Candy["7"]
	if len(candy) != 2 || !candy[0].OK || candy[0].GroupID != 1 || candy[0].Effort != "none" {
		t.Fatalf("candy: %+v", candy)
	}
	fps := state.Fingerprint["7"]
	if len(fps) != 1 || fps[0].Samples != nil || fps[0].Status != "completed" || fingerprintCalls.Load() != 4 || fps[0].InputTokens != 8 {
		t.Fatalf("fingerprint: %+v", fps)
	}
	fp := evaluationRecord[fingerprintResult](t, "fingerprint", fps[0].ID)
	if len(fp.Samples) != 3 {
		t.Fatalf("sample count: %d", len(fp.Samples))
	}
	pages := state.Pelican["7"]
	if len(pages) != 1 || pages[0].HTML != "" || pages[0].Variant != "original" || evaluationRecord[pelicanResult](t, "pelican", pages[0].ID).HTML != pelicanAnswer {
		t.Fatalf("pelican: %+v", pages)
	}
	if sw := state.SIWC["7"]; len(sw) != 1 || sw[0].Status != "available" || sw[0].Model != "fixture-siwc" || sw[0].InputTokens != 2 || sw[0].OutputTokens != 3 || evaluationRecord[siwcResult](t, "siwc", sw[0].ID) != sw[0] {
		t.Fatalf("siwc: %+v", sw)
	}
	if rs := state.Audio["7"]; len(rs) != 1 || rs[0].Status != "heard" || rs[0].Answer != "LSLLSL" || rs[0].GroupID != 1 || rs[0].AccountID != 7 {
		t.Fatalf("audio: %+v", rs)
	}
	if _, status := Clear("audio"); status != 200 {
		t.Fatal(status)
	}
	if after := evaluationState(t); len(after.Audio) != 0 || len(after.Candy["7"]) != 2 || len(after.Fingerprint["7"]) != 1 || len(after.SIWC["7"]) != 1 || len(after.Pelican["7"]) != 1 {
		t.Fatal("Incorrect audio clear scope.")
	}
	resolved, sent := resolveCalls.Load(), supplierCalls.Load()
	if _, err := Start(context.Background(), StartRequest{Type: "pelican", Targets: []Target{{1, 7}}, Model: "fixture", Variant: "unknown"}); err == nil || resolveCalls.Load() != resolved || supplierCalls.Load() != sent {
		t.Fatal("unknown version reached account resolution or supplier")
	}
	pelicanAnswer = "```html\n<html>fallback</html>\n```\n```SVG\n<svg>composite</svg>\n```"
	runPelicanFixture := func(model, variant string) pelicanResult {
		t.Helper()
		if _, err := Start(t.Context(), StartRequest{Type: "pelican", Targets: []Target{{1, 7}}, Model: model, Variant: variant}); err != nil {
			t.Fatal(err)
		}
		waitIdle(t)
		pages := evaluationState(t).Pelican["7"]
		summary := pages[len(pages)-1]
		if summary.Variant != variant || summary.HTML != "" {
			t.Fatalf("pelican summary: %+v", summary)
		}
		return evaluationRecord[pelicanResult](t, "pelican", summary.ID)
	}
	composite := runPelicanFixture("fixture-pelican-all", "all-in-one")
	if composite.Variant != "all-in-one" || !strings.HasSuffix(composite.HTML, "<svg>composite</svg>") {
		t.Fatalf("composite routing: %+v", composite)
	}
	for _, answer := range []string{"No HTML in this answer", "<html>" + strings.Repeat("x", 256<<10) + "</html>"} {
		pelicanAnswer = answer
		result := runPelicanFixture("fixture-pelican-orig", "original")
		if result.Status != "failed" || result.Error == "" || result.HTML != "" || result.Variant != "original" {
			t.Fatalf("invalid HTML reported completed: %+v", result)
		}
	}
	block = true
	summary, err := Start(context.Background(), StartRequest{Type: "candy", Targets: []Target{{2, 7}}, Model: "fixture", Runs: 3})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("sender not started")
	}
	busy, err := Start(context.Background(), StartRequest{Type: "pelican", Targets: []Target{{1, 7}}, Model: "fixture"})
	if err != nil || len(busy.Busy) != 1 {
		t.Fatalf("cross-type busy failed: %+v %v", busy, err)
	}
	if !Cancel(summary.Started[0].ID) {
		t.Fatal("cancel not accepted")
	}
	waitIdle(t)
	candy = evaluationState(t).Candy["7"]
	last := candy[len(candy)-1]
	if last.Status != "cancelled" || last.OK {
		t.Fatalf("cancel saved as success: %+v", last)
	}
	summary, err = Start(context.Background(), StartRequest{Type: "fingerprint", Targets: []Target{{2, 7}}, Model: "fixture", Concurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("fingerprint sender not started")
	}
	if !Cancel(summary.Started[0].ID) {
		t.Fatal("fingerprint cancel not accepted")
	}
	waitIdle(t)
	if latest := evaluationRecord[fingerprintResult](t, "fingerprint", evaluationState(t).Fingerprint["7"][1].ID); latest.Status != "cancelled" || len(latest.Samples) != 1 {
		t.Fatalf("fingerprint cancellation: %+v", latest)
	}
	summary, err = Start(context.Background(), StartRequest{Type: "pelican", Targets: []Target{{1, 7}}, Model: "fixture", Variant: "all-in-one"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("Pelican sender not started")
	}
	Cancel(summary.Started[0].ID)
	waitIdle(t)
	pages = evaluationState(t).Pelican["7"]
	if latest := pages[len(pages)-1]; latest.Status != "cancelled" || latest.Variant != "all-in-one" {
		t.Fatalf("Pelican cancellation: %+v", latest)
	}
}

func loadSeededHistory(t *testing.T, dir, scenario string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCodexHistoryLoad$")
	cmd.Env = append(os.Environ(), "CODEX_HISTORY_DIR="+dir, "CODEX_HISTORY_CASE="+scenario)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", scenario, err, output)
	}
}

func TestCodexHistoryLoad(t *testing.T) {
	dir := os.Getenv("CODEX_HISTORY_DIR")
	if dir == "" {
		return
	}
	Initialize(dir, nil, nil)
	defer StopEvaluation()
	state := evaluationState(t)
	scenario := os.Getenv("CODEX_HISTORY_CASE")
	switch scenario {
	case "invalid", "backup", "save":
		if state.StorageError == "" {
			t.Fatal("Missing storage error")
		}
		if scenario != "invalid" && (len(state.Fingerprint["7"]) != 1 || state.Pelican["7"][0].Variant != "original") {
			t.Fatal("Migration discarded records")
		}
		if _, status := Clear("all"); status != 500 {
			t.Fatal(status)
		}
		return
	}
	if state.StorageError != "" {
		t.Fatal(state.StorageError)
	}
	switch scenario {
	case "match":
		records := state.Fingerprint["7"]
		if len(records) != 4 || records[3].ModelMatch != nil {
			t.Fatal(records)
		}
		for i, want := range []bool{true, true, false} {
			detail := evaluationRecord[fingerprintResult](t, "fingerprint", records[i].ID)
			if got := records[i].ModelMatch; got == nil || *got != want || detail.ModelMatch == nil || *detail.ModelMatch != want {
				t.Fatalf("record %d: want model_match=%t", i+1, want)
			}
		}
	case "retention":
		if len(state.Candy["7"]) != 20 || state.Candy["7"][0].RunID != "run-5" || len(state.Pelican["7"]) != 20 || state.Pelican["7"][0].Variant != "all-in-one" {
			t.Fatal("Incorrect history window")
		}
		if rs := state.Audio["7"]; len(rs) != 20 || rs[0].RunID != "audio-5" || rs[19].RunID != "audio-24" {
			t.Fatalf("Audio history window: %+v", rs)
		}
		if _, status := Clear("siwc"); status != 200 {
			t.Fatal(status)
		}
		path := filepath.Join(dir, "codex-eval", "history.json")
		if err := os.Rename(path, path+".saved"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		if _, status := Clear("candy"); status != 500 || len(evaluationState(t).Candy["7"]) != 20 || evaluationState(t).StorageError == "" {
			t.Fatal("Failed clear discarded history")
		}
		for _, scope := range []string{"audio", "all"} {
			_, status := Clear(scope)
			after := evaluationState(t)
			if status != 500 || after.StorageError == "" || len(after.Audio["7"]) != 20 || after.Audio["7"][0].RunID != "audio-5" || len(after.Candy["7"]) != 20 {
				t.Fatalf("Failed %s clear discarded history.", scope)
			}
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if _, status := Clear("all"); status != 200 || len(evaluationState(t).Audio) != 0 {
			t.Fatal("Clear all did not remove audio history.")
		}
	case "original", "all-in-one":
		if len(state.Candy["7"]) != 1 || state.Candy["7"][0].RunID != "old-candy" || len(state.Pelican["7"]) != 1 || state.Pelican["7"][0].Variant != scenario {
			t.Fatal("Migration changed the history")
		}
		if evaluationRecord[pelicanResult](t, "pelican", "old-pelican").HTML != "<html>old</html>" {
			t.Fatal("Migration changed the page")
		}
	default:
		t.Fatal(scenario)
	}
}

func TestCodexHistoryMigration(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "codex-eval")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "history.json")
	seed := func(data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(t *testing.T, name string) string {
		t.Helper()
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" {
			info, err := os.Stat(name)
			if err != nil {
				t.Fatal(err)
			}
			if mode := info.Mode().Perm(); mode != 0600 {
				t.Fatalf("%s: got mode %04o, want 0600", name, mode)
			}
		}
		return string(data)
	}
	const records = `"results":{"7":[{"account_id":7,"group_id":1,"run_id":"old-candy","model":"preserved","ok":true,"answer":"21"}]},"pelicans":{"7":[{"id":"old-pelican","account_id":7,"group_id":1,"run_id":"old-run","model":"preserved","html":"<html>old</html>"`
	for version := range 4 {
		variant := "original"
		data := "{" + records + `}]},"fingerprints":{"7":[{"attribution":"retired"}]},"modeltraces":{"7":[{"id":"retired"}]}}`
		if version > 0 {
			if version >= 2 {
				variant = "all-in-one"
			}
			var siwc string
			if version == 3 {
				siwc = `,"siwc":{"7":[{"id":"old-siwc","status":"available"}]}`
			}
			data = fmt.Sprintf(`{"schema_version":%d,%s,"variant":"all-in-one"}]},"fingerprints":{"7":[{"id":"fp","model":"preserved","status":"completed"}]}%s}`, version, records, siwc)
		}
		seed(data)
		backup := filepath.Join(root, fmt.Sprintf("history.v%d.json", version))
		if version == 1 {
			if err := os.Mkdir(backup, 0700); err != nil {
				t.Fatal(err)
			}
			loadSeededHistory(t, dir, "backup")
			if read(t, path) != data {
				t.Fatal("Backup failure changed the source")
			}
			if err := os.Remove(backup); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(backup, nil, 0600); err != nil {
				t.Fatal(err)
			}
			t.Run("save failure", func(t *testing.T) {
				if err := os.Chmod(root, 0500); err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := os.Chmod(root, 0700); err != nil {
						t.Error(err)
					}
				}()
				probe := filepath.Join(root, "write-probe")
				if err := os.WriteFile(probe, nil, 0600); err == nil {
					if err := os.Remove(probe); err != nil {
						t.Fatal(err)
					}
					t.Skip("This process can create files in a directory with mode 0500.")
				} else if !os.IsPermission(err) {
					t.Fatal(err)
				}
				loadSeededHistory(t, dir, "save")
				if read(t, backup) != data || read(t, path) != data {
					t.Fatal("Migration save changed the source or backup")
				}
			})
			if err := os.Chmod(backup, 0644); err != nil {
				t.Fatal(err)
			}
		}
		loadSeededHistory(t, dir, variant)
		raw := read(t, path)
		var saved persistedState
		if json.Unmarshal([]byte(raw), &saved) != nil || saved.SchemaVersion != 4 || saved.Pelicans["7"][0].Variant != variant || saved.Results["7"][0].Status != "" || saved.Results["7"][0].Attempts != 0 || read(t, backup) != data {
			t.Fatal(raw)
		}
		if version == 3 && (len(saved.SIWC["7"]) != 1 || saved.SIWC["7"][0].ID != "old-siwc" || saved.SIWC["7"][0].Status != "available") {
			t.Fatal("Migration changed the SIWC record.")
		}
		if version == 0 && (len(saved.Fingerprints) != 0 || strings.Contains(raw, "retired")) {
			t.Fatal(raw)
		}
		if version > 0 && (saved.Fingerprints["7"][0].ID != "fp" || saved.Fingerprints["7"][0].Model != "preserved") {
			t.Fatal(raw)
		}
		if err := os.Remove(backup); err != nil {
			t.Fatal(err)
		}
		loadSeededHistory(t, dir, variant)
		if _, err := os.Stat(backup); !os.IsNotExist(err) || read(t, path) != raw {
			t.Fatal("Reload changed the migrated history")
		}
	}
	for _, data := range []string{`{"schema_version":null,"results":{"7":[]}}`, `{"schema_version":0}`, `{"schema_version":5}`, "null"} {
		seed(data)
		loadSeededHistory(t, dir, "invalid")
		if read(t, path) != data {
			t.Fatal("Invalid history changed")
		}
	}
	var candy, pages, audios []string
	for n := range 25 {
		candy = append(candy, fmt.Sprintf(`{"run_id":"run-%d"}`, n))
		audios = append(audios, fmt.Sprintf(`{"run_id":"audio-%d","status":"heard","answer":"LSLLSL"}`, n))
		pages = append(pages, fmt.Sprintf(`{"variant":%q}`, []string{"original", "all-in-one"}[n%2]))
	}
	seed(fmt.Sprintf(`{"schema_version":4,"results":{"7":[%s]},"pelicans":{"7":[%s]},"audios":{"7":[%s]}}`, strings.Join(candy, ","), strings.Join(pages, ","), strings.Join(audios, ",")))
	loadSeededHistory(t, dir, "retention")
	var saved persistedState
	if json.Unmarshal([]byte(read(t, path+".saved")), &saved) != nil || len(saved.Results["7"]) != 20 || len(saved.Pelicans["7"]) != 20 || saved.Pelicans["7"][1].Variant != "original" {
		t.Fatal("Incorrect saved history window")
	}
	if rs := saved.Audios["7"]; len(rs) != 20 || rs[0].RunID != "audio-5" || rs[19].Answer != "LSLLSL" {
		t.Fatalf("Saved audio window: %+v", rs)
	}
}

func TestStopEvaluationDuringResolve(t *testing.T) {
	resetInspectionTestState(t)
	sending, cancelled := make(chan struct{}), make(chan struct{})
	resolving, release := make(chan struct{}), make(chan struct{})
	finish := make(chan struct{})
	var calls atomic.Int32
	Initialize(t.TempDir(), func(ctx context.Context, id int64, _ []byte, _ http.Header) (*http.Response, error) {
		calls.Add(1)
		if id != 71 {
			return nil, fmt.Errorf("unexpected worker for %d", id)
		}
		close(sending)
		<-ctx.Done()
		close(cancelled)
		select {
		case <-finish:
		case <-t.Context().Done():
		}
		return nil, ctx.Err()
	}, func(ctx context.Context, id int64) (string, error) {
		if id == 72 {
			close(resolving)
			select {
			case <-release:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		return "selected", nil
	})
	t.Cleanup(StopEvaluation)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	first, err := Start(ctx, StartRequest{Type: "siwc", Targets: []Target{{1, 71}}})
	if err != nil || len(first.Started) != 1 {
		t.Fatalf("first start: %+v %v", first, err)
	}
	select {
	case <-sending:
	case <-ctx.Done():
		t.Fatal("worker did not start")
	}
	var late StartSummary
	var lateErr error
	returned := make(chan struct{})
	go func() {
		late, lateErr = Start(ctx, StartRequest{Type: "siwc", Targets: []Target{{1, 72}}})
		close(returned)
	}()
	select {
	case <-resolving:
	case <-ctx.Done():
		t.Fatal("second start did not reach the resolver")
	}
	stopped := make(chan int, 1)
	go func() {
		StopEvaluation()
		raw, err := State()
		var state evaluationSnapshot
		if err != nil || json.Unmarshal(raw, &state) != nil {
			t.Error("Cannot read drain state", err)
		}
		stopped <- len(state.Active)
	}()
	select {
	case <-cancelled:
	case <-ctx.Done():
		t.Fatal("shutdown did not cancel the first worker")
	}
	close(release)
	select {
	case <-returned:
		if lateErr == nil || len(late.Started) != 0 {
			t.Errorf("late start: %+v %v", late, lateErr)
		}
	case <-ctx.Done():
		t.Fatal("late start did not return")
	}
	state := evaluationState(t)
	if len(state.Active) != 1 || state.Active[0].Target.AccountID != 71 || state.Active[0].Status != "cancelling" {
		t.Error("only the first worker should remain during shutdown")
	}
	select {
	case <-stopped:
		t.Fatal("shutdown returned before the worker finished")
	default:
	}
	close(finish)
	select {
	case remaining := <-stopped:
		postDrain := evaluationState(t)
		if remaining != 0 || len(postDrain.Active) != 0 || len(postDrain.SIWC["72"]) != 0 || calls.Load() != 1 {
			t.Fatalf("shutdown left %d workers after %d sends", remaining, calls.Load())
		}
	case <-ctx.Done():
		t.Fatal("shutdown did not join the worker")
	}
}

func TestCodexEvalStreamSemantics(t *testing.T) {
	text := "event: usage\ndata: {\"type\":\"response.in_progress\",\"response\":{\"usage\":{\"input_tokens\":7}}}\n\n" +
		"data: {\"type\":\"response.output_item.done\",\"item\":{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"21\"}]}}\n\n" +
		"data: {\"type\":\"response.done\",\"response\":{\"status\":\"completed\",\"output\":[],\"usage\":{\"output_tokens\":3}}}"
	out, err := readResponseStream(strings.NewReader(text))
	if err != nil || out.Usage.InputTokens != 7 || out.Usage.OutputTokens != 3 || len(out.Output) != 1 {
		t.Fatalf("stream: %+v %v", out, err)
	}
	out, err = readResponseStream(strings.NewReader("data: {\"type\":\"response.in_progress\",\"response\":{\"usage\":{\"input_tokens\":9}}}\n\ndata: {\"type\":\"error\",\"message\":\"actual failure\"}\n\n"))
	if err == nil || !strings.Contains(err.Error(), "actual failure") || out.Usage.InputTokens != 9 {
		t.Fatalf("failed usage: %+v %v", out, err)
	}
}
func TestSIWCClassifications(t *testing.T) {
	cases := []struct {
		name       string
		httpStatus int
		body       string
		wantStatus string
		wantCode   string
		wantError  string
	}{
		{
			name:       "restricted",
			httpStatus: 403,
			body:       `{"error":{"code":"subscription_sharing_user_not_eligible","message":"Your account is not eligible to use subscription sharing"}}`,
			wantStatus: "restricted",
			wantCode:   "subscription_sharing_user_not_eligible",
			wantError:  "Your account is not eligible to use subscription sharing",
		},
		{
			name:       "limited-by-code",
			httpStatus: 403,
			body:       `{"error":{"code":"subscription_sharing_usage_limit_exceeded","message":"Usage limit exceeded"}}`,
			wantStatus: "limited",
			wantCode:   "subscription_sharing_usage_limit_exceeded",
			wantError:  "Usage limit exceeded",
		},
		{
			name:       "limited-by-429",
			httpStatus: 429,
			body:       `{"error":{"code":"rate_limit_exceeded","message":"Too many requests"}}`,
			wantStatus: "limited",
			wantCode:   "rate_limit_exceeded",
			wantError:  "Too many requests",
		},
		{
			name:       "auth-error-by-code",
			httpStatus: 403,
			body:       `{"error":{"code":"subscription_sharing_invalid_user","message":"Invalid user"}}`,
			wantStatus: "auth_error",
			wantCode:   "subscription_sharing_invalid_user",
			wantError:  "Invalid user",
		},
		{
			name:       "auth-error-by-401",
			httpStatus: 401,
			body:       `{"error":{"code":"invalid_api_key","message":"Unauthorized"}}`,
			wantStatus: "auth_error",
			wantCode:   "invalid_api_key",
			wantError:  "Unauthorized",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			Initialize(t.TempDir(), func(_ context.Context, _ int64, body []byte, headers http.Header) (*http.Response, error) {
				if headers.Get("User-Agent") != "cpa-siwc-check/0.4.10" {
					t.Fatalf("unexpected User-Agent: %s", headers.Get("User-Agent"))
				}
				return &http.Response{
					StatusCode: tc.httpStatus,
					Body:       io.NopCloser(strings.NewReader(tc.body)),
				}, nil
			}, nil)
			res := evaluateSIWC(credential{ID: "7", Target: Target{1, 7}, Name: "codex-oauth", ctx: context.Background()}, "gpt-5.4")
			if res.Status != tc.wantStatus || res.Code != tc.wantCode || res.Error != tc.wantError || res.HTTPStatus != tc.httpStatus {
				t.Fatalf("got %+v, want status=%s code=%s err=%s http=%d", res, tc.wantStatus, tc.wantCode, tc.wantError, tc.httpStatus)
			}
		})
	}
}
