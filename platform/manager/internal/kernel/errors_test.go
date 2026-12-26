package kernel

import (
	"errors"
	"fmt"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/cqrs"
)

func TestCodesAreTheLibrarysClosedSet(t *testing.T) {
	for _, c := range []ErrorCode{
		CodeNotFound, CodePreconditionFailed, CodeUnauthorized, CodeForbidden,
		CodeConflict, CodeUnavailable, CodeInvalidCommand, CodeInternal,
	} {
		if !cqrs.KnownCode(c) {
			t.Errorf("code %q is not in the closed vocabulary", c)
		}
	}
}

func TestAbsentRefusesUnavailableAndNamesTheModule(t *testing.T) {
	err := Absent("signals")
	if err.Code != CodeUnavailable {
		t.Fatalf("code = %q, want %q", err.Code, CodeUnavailable)
	}
	if !errors.Is(err, ErrModuleAbsent) {
		t.Fatalf("errors.Is(%v, ErrModuleAbsent) = false", err)
	}
	if want := `unavailable: module "signals" is not composed`; err.Error() != want {
		t.Fatalf("Error() = %q, want %q", err.Error(), want)
	}
	if !err.Code.Retryable() {
		t.Fatal("an absent module may be composed by a later start, so it is retryable")
	}
	if err.Validate() != nil {
		t.Fatalf("an absent-module refusal must itself be valid: %v", err.Validate())
	}
}

func TestRefuseWrappedKeepsTheCauseReachable(t *testing.T) {
	cause := errors.New("disk")
	err := fmt.Errorf("while saving: %w", RefuseWrapped(CodeConflict, "write lost", cause))
	if !errors.Is(err, cause) {
		t.Fatal("the cause must stay reachable through errors.Is")
	}
	if got := CodeOf(err); got != CodeConflict {
		t.Fatalf("CodeOf = %q, want %q", got, CodeConflict)
	}
	if got := Refuse(CodeNotFound, "x"); got.Code != CodeNotFound || got.Detail != "x" {
		t.Fatalf("Refuse = %+v", got)
	}
}

func TestCodeOf(t *testing.T) {
	if got := CodeOf(nil); got != "" {
		t.Fatalf("CodeOf(nil) = %q, want empty", got)
	}
	if got := CodeOf(errors.New("boom")); got != CodeInternal {
		t.Fatalf("a non-refusal is %q, got %q", CodeInternal, got)
	}
}
