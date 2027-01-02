package action

import (
	"context"
	"errors"
	"testing"

	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
)

func TestActionInvocationAssuranceValidationConditions(t *testing.T) {
	validated := actionmodel.ActionInvocation{AssuranceValidated: true, AssuranceEvidence: map[string]string{"grant_id": "incoming"}}
	called := false
	result, err := actionValidateInvocationAssurance(t.Context(), func(_ context.Context, in actionmodel.ActionInvocation) (map[string]string, error) {
		if in.AssuranceValidated || in.AssuranceEvidence != nil {
			t.Fatal("received caller-supplied assurance")
		}
		called = true
		return map[string]string{"grant_id": "verified"}, nil
	}, validated)
	if err != nil || !called || !result.AssuranceValidated || result.AssuranceEvidence["grant_id"] != "verified" {
		t.Fatalf("result=%+v called=%v err=%v", result, called, err)
	}
	if result, err := actionValidateInvocationAssurance(t.Context(), nil, validated); err != nil || result.AssuranceValidated || result.AssuranceEvidence != nil {
		t.Fatalf("no validator: result=%+v err=%v", result, err)
	}

	want := errors.New("assurance provider unavailable")
	input := actionmodel.ActionInvocation{}
	result, err = actionValidateInvocationAssurance(t.Context(), func(context.Context, actionmodel.ActionInvocation) (map[string]string, error) {
		return nil, want
	}, input)
	if !errors.Is(err, want) || result.AssuranceValidated {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}
