// sub2api-package: backend/internal/codexeval
package codexeval

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestFingerprintUpstreamParity(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(os.Getenv("SUB2API_ASSETS"), "lm-detector-golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name    string
		Outputs []struct {
			Text          string
			ExpectedCount int `json:"expected_count"`
		}
		Expected *fingerprintAttribution
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) != 12 {
		t.Fatalf("got %d reference cases, want 12", len(cases))
	}
	if sharedDetector.rerank == nil || !sharedDetector.rerank.transitions {
		t.Fatal("the detector must rerank with sequence transitions")
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			replies := make([]fingerprintReply, len(tc.Outputs))
			for i, output := range tc.Outputs {
				replies[i] = prepareFingerprint(output.Text, output.ExpectedCount)
			}
			got, err := analyzeFingerprint(replies)
			if err != nil {
				t.Fatal(err)
			}
			want := tc.Expected
			if want == nil {
				if got != nil {
					t.Fatalf("unexpected attribution: %s", got.Prediction)
				}
				return
			}
			if got == nil || got.Decision != want.Decision || got.Prediction != want.Prediction ||
				got.PredictionName != want.PredictionName || got.FamilyPrediction != want.FamilyPrediction ||
				got.Used != want.Used || !slices.Equal(got.Diagnostics, want.Diagnostics) || len(got.Results) != len(want.Results) {
				t.Fatalf("attribution mismatch: got %+v, want %q with diagnostics %v", got, want.Prediction, want.Diagnostics)
			}
			if got.Sequence == nil || got.Sequence.ModelLike != want.Sequence.ModelLike {
				t.Fatalf("sequence = %+v, want %+v", got.Sequence, want.Sequence)
			}
			checkNumber(t, "lag-1 autocorrelation", &got.Sequence.Autocorrelation, &want.Sequence.Autocorrelation)
			checkNumber(t, "small-step share", &got.Sequence.SmallStepShare, &want.Sequence.SmallStepShare)
			checkNumber(t, "top probability", got.Probability, want.Probability)
			for i, candidate := range got.Results {
				expected := want.Results[i]
				checkNumber(t, candidate.Model+" probability", candidate.Probability, expected.Probability)
				checkNumber(t, candidate.Model+" score", &candidate.Score, &expected.Score)
				candidate.Probability, expected.Probability = nil, nil
				candidate.Score, expected.Score = 0, 0
				if candidate != expected {
					t.Fatalf("rank %d = %+v, want %+v", i+1, candidate, expected)
				}
			}
		})
	}
}

func TestFingerprintThreeLagAcceptance(t *testing.T) {
	numbers := make([]int, 300)
	pattern := []int{1, 81, 161, 241, 321, 1, 81, 161, 241, 321, 321}
	for i := range numbers {
		numbers[i] = pattern[i%len(pattern)]
	}
	shape := sequenceShape([][]int{numbers}, false)
	if shape.Autocorrelation <= -0.23 || shape.SmallStepShare <= 0.05 || !shape.ModelLike {
		t.Fatalf("three-lag acceptance = %+v", shape)
	}
}

func TestNearbyPairThreshold(t *testing.T) {
	// The first 9, 10, or 11 identical values give 21, 24, or 27 close pairs out of 300.
	for _, repeated := range []int{9, 10, 11} {
		numbers := make([]int, 102)
		for i := range numbers {
			numbers[i] = 1 + 70*(max(0, i-repeated+1)%5)
		}
		answers := [][]int{numbers}
		base, reranked := sequenceShape(answers, false), sequenceShape(answers, true)
		if base.Autocorrelation <= -0.23 || base.SmallStepShare <= 0.05 ||
			base.ModelLike != (repeated == 9) || reranked.ModelLike != (repeated <= 10) {
			t.Fatalf("nearby share %.3f: base %+v, reranked %+v", nearbyPairShare(numbers), base, reranked)
		}
	}
}

func TestFingerprintUncalibrated(t *testing.T) {
	d := *sharedDetector
	scores := make([]float64, len(d.models))
	if d.calibration == nil || d.calibration.Tau != d.calibration.TransitionTau || len(d.calibrate(scores)) != 84 {
		t.Fatal("expected transition calibration for 84 models")
	}
	d.baseSHA256 = "different bank"
	if got := d.calibrate(scores); got != nil {
		t.Fatal("a calibration for another bank must not produce probabilities")
	}
}

func TestFingerprintModelMatch(t *testing.T) {
	resetInspectionTestState(t)
	Initialize(t.TempDir(), nil, nil)
	meta := recordMeta{Model: "deepseek/deepseek-flash", Status: "completed"}
	current := fingerprintResult{recordMeta: meta, Attribution: &fingerprintAttribution{Prediction: deepseekFlash}}
	legacy := fingerprintResult{recordMeta: meta, Attribution: &fingerprintAttribution{Prediction: legacyDeepSeekFlash}}
	mismatch := legacy
	current.compareModel(deepseekFlash)
	mismatch.compareModel(deepseekFlash)
	if current.ModelMatch == nil || !*current.ModelMatch || mismatch.ModelMatch == nil || *mismatch.ModelMatch {
		t.Fatal("new runs must compare DeepSeek Flash against the current model")
	}
	mu.Lock()
	fingerprintResults["7"] = []fingerprintResult{legacy, current, mismatch, {recordMeta: meta}}
	err := saveStateLocked()
	mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	resetInspectionTestState(t)
	loadState()
	records := fingerprintResults["7"]
	if stateLoadError != nil || len(records) != 4 {
		t.Fatalf("loaded %d records: %v", len(records), stateLoadError)
	}
	for i, want := range []bool{true, true, false} {
		if got := records[i].summary().ModelMatch; got == nil || *got != want {
			t.Fatalf("record %d: want model_match=%t", i+1, want)
		}
	}
	if records[3].ModelMatch != nil {
		t.Fatal("a record without attribution must have no verdict")
	}
	after, err := os.ReadFile(statePath)
	if err != nil || string(after) != string(before) || !strings.Contains(string(after), `"schema_version":3`) {
		t.Fatalf("loadState must keep the schema 3 file unchanged: %v", err)
	}
}

func TestFingerprintParticipationStopsWithoutHistory(t *testing.T) {
	oldDelay := retryDelay
	retryDelay = time.Millisecond
	t.Cleanup(func() { retryDelay = oldDelay })
	for _, sentBeforeStop := range []int{0, 1} {
		resetInspectionTestState(t)
		calls := 0
		Initialize(t.TempDir(), func(context.Context, int64, []byte, http.Header) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader("temporary"))}, nil
		}, nil)
		p := &fingerprintProgress{Total: 3, Concurrency: 1}
		fingerprintRunning["7"] = p
		auth := credential{ID: "7", Target: Target{AccountID: 7}, ctx: context.Background()}
		runFingerprint(auth.ctx, auth, "fixture", p, func() error {
			if calls >= sentBeforeStop {
				return errInspectionStopped
			}
			return nil
		})
		if calls != sentBeforeStop || len(fingerprintResults["7"]) != 0 || fingerprintRunning["7"] != nil || p.Done != 0 {
			t.Fatalf("stopped run: calls=%d progress=%+v history=%+v", calls, p, fingerprintResults["7"])
		}
	}
}

func checkNumber(t *testing.T, label string, got, want *float64) {
	t.Helper()
	if (got == nil) != (want == nil) {
		t.Fatalf("%s: got probability=%t, want probability=%t", label, got != nil, want != nil)
	}
	if got != nil && !(math.Abs(*got-*want) <= 1e-9) {
		t.Fatalf("%s = %.12g, want %.12g", label, *got, *want)
	}
}

func TestFingerprintReplyPreparation(t *testing.T) {
	if got := parseNumbers("生成 300 个：1, 22, 355, 0, 356, 99。完成 4"); !slices.Equal(got, []int{1, 22, 355, 99}) {
		t.Fatalf("parsed %v", got)
	}
	if prepareFingerprint(strings.Repeat("42,", 164), 300).Valid() || !prepareFingerprint(strings.Repeat("42,", 165), 300).Valid() {
		t.Fatal("expected a minimum of 165 numbers for a challenge of 300")
	}
}

func TestFingerprintParseAndChallenges(t *testing.T) {
	for text, want := range map[string][]int{
		"生成 300 个：1, 22, 355, 0, 356, 99。完成 4": {1, 22, 355, 99},
		"1,2 words 3,4": {1, 2}, "1,2 中文 3,4,5": {3, 4, 5}, "1,2 😀 3,4": {1, 2, 3, 4},
	} {
		if got := parseNumbers(text); !reflect.DeepEqual(got, want) {
			t.Fatalf("parse %q = %v, want %v", text, got, want)
		}
	}
	instructed, prefixed := 0, 0
	for _, c := range fingerprintSuite {
		if c.Instructions != "" {
			instructed++
		}
		if strings.Contains(c.Prompt, "\n\nFinal task:\n") {
			prefixed++
		}
	}
	if len(fingerprintSuite) != 36 || instructed != 12 || prefixed != 9 {
		t.Fatalf("suite: %d challenges, %d with instructions, %d with a user prefix", len(fingerprintSuite), instructed, prefixed)
	}
	seen := map[string]bool{}
	for _, c := range fingerprintChallenges() {
		if seen[c.Prompt] || !slices.Contains(fingerprintSuite, c) {
			t.Fatalf("bad challenge: %+v", c)
		}
		seen[c.Prompt] = true
	}
	if fingerprintModelID("openai/GPT-6.1-sol", deepseekFlash) != "gpt-6-astra" ||
		fingerprintModelID("deepseek/deepseek-flash", deepseekFlash) != "deepseek-v4.1-flash-1214" ||
		fingerprintModelID("deepseek/deepseek-flash", legacyDeepSeekFlash) != "deepseek-v4.1-flash-1017" ||
		fingerprintModelID("gpt-6-sol", deepseekFlash) != "gpt-6-sol" {
		t.Fatal("aliased models must compare as their candidates")
	}
}

func TestFingerprintRevisionAndPreparedReply(t *testing.T) {
	if want := fmt.Sprintf("sha256:%x", sha256.Sum256(detectorFile)); detectorRevision != want {
		t.Fatalf("revision = %s, want %s", detectorRevision, want)
	}
	if got, err := analyzeFingerprint([]fingerprintReply{prepareFingerprint("1, 2", 300)}); err != nil || got != nil {
		t.Fatalf("short output: attribution %+v, error %v", got, err)
	}
	reply := prepareFingerprint(strings.Repeat("42,", 301), 300)
	if !reply.Valid() || reply.Count() != 300 || strings.HasSuffix(reply.Text, ",") {
		t.Fatalf("reply truncation = %+v", reply)
	}
	if got, err := analyzeFingerprint([]fingerprintReply{reply}); err != nil || got == nil || got.Used != 1 || got.Decision != "not_model" || got.Results != nil {
		t.Fatalf("repeated numbers: attribution %+v, error %v", got, err)
	}
	if len(detectorFile) != 12459328 || sharedDetector.bankBuiltAt != "2026-12-18T17:45:14.810Z" || pluginVersion != "0.4.9" {
		t.Fatal("detector assets do not match v0.4.9")
	}
	page := string(Page())
	if !strings.Contains(page, "<!-- Dubias\n"+fingerprintLicense) || !strings.Contains(page, "版本 v0.4.9") ||
		!strings.Contains(page, "const FP_REQUESTS = 3;") {
		t.Fatal("the page must include the detector license, release version, and challenge count")
	}
}
