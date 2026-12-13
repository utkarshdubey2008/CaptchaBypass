package owncaptcha

import (
	"context"
	"encoding/base64"
	"os"
	"testing"

	"captchabypass/internal/registry"
)

func solve(t *testing.T, fields map[string]string) (answer, status string, extra map[string]any) {
	t.Helper()
	raw, err := os.ReadFile("../shapes/testdata/test_captcha.png")
	if err != nil {
		t.Fatal(err)
	}
	fields["image_base64"] = base64.StdEncoding.EncodeToString(raw)
	env := Solver{}.Solve(context.Background(), registry.Request{Extra: fields})
	return env.Token, env.Status, env.Extra
}

func TestSolveSum(t *testing.T) {
	ans, status, extra := solve(t, map[string]string{"question": "Sum of numbers in green squares?"})
	if ans != "13" {
		t.Fatalf("answer %v want 13 (status %s, extra %v)", ans, status, extra)
	}
	if extra["operation"] != "sum" || extra["colour"] != "green" || extra["shape"] != "square" {
		t.Fatalf("extra %v", extra)
	}
}

func TestSolveCount(t *testing.T) {
	ans, _, extra := solve(t, map[string]string{"q": "How many green squares?"})
	if ans != "2" {
		t.Fatalf("answer %v want 2 (extra %v)", ans, extra)
	}
	if extra["operation"] != "count" {
		t.Fatalf("operation %v", extra["operation"])
	}
}

func TestMissingQuestion(t *testing.T) {
	env := Solver{}.Solve(context.Background(), registry.Request{Extra: map[string]string{}})
	if env.OK || env.Error == "" {
		t.Fatalf("expected a failure with a hint, got %+v", env)
	}
}

func TestUnknownQuestion(t *testing.T) {
	env := Solver{}.Solve(context.Background(), registry.Request{Extra: map[string]string{"question": "How many blobs?"}})
	if env.OK || env.Error == "" {
		t.Fatalf("expected a parse failure, got %+v", env)
	}
}

func TestModes(t *testing.T) {
	want := map[string]bool{"shapes": true, "owncaptcha": true, "coloured_shapes": true, "shape_math": true}
	for _, m := range (Solver{}).Modes() {
		delete(want, m)
	}
	for m := range want {
		t.Errorf("mode %q missing", m)
	}
}
