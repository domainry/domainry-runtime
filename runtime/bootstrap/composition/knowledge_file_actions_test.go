package composition

import (
	"context"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-knowledge-sdk/files"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
)

type knowledgeFileProbe struct {
	actor   files.Authority
	file    files.File
	binding files.Binding
	err     error
}

func (p *knowledgeFileProbe) Get(_ context.Context, actor files.Authority, _ string) (files.File, error) {
	p.actor = actor
	return p.file, p.err
}

func (p *knowledgeFileProbe) Bind(_ context.Context, actor files.Authority, _ string, binding files.Binding) error {
	p.actor, p.binding = actor, binding
	return p.err
}

func TestKnowledgeFileActionsUseDeploymentAndCurrentSubject(t *testing.T) {
	store := &knowledgeFileProbe{file: files.File{TenantID: "tenant", ID: "f", CreatedBy: "uploader"}}
	actions := knowledgeFileActions{runtimeID: "deployment", store: store}
	actor := runtimeext.Principal{UserID: "current"}
	want := files.Authority{RuntimeID: "deployment", TenantID: "tenant", SubjectID: "current"}
	query := runtimeext.KnowledgeFileReadRequest{FileID: "f"}
	evidence, err := actions.read(t.Context(), "tenant", actor, query)
	if err != nil || evidence.CreatedBy != "uploader" || store.actor != want {
		t.Fatalf("read authority=%+v evidence=%+v err=%v", store.actor, evidence, err)
	}
	for _, wrong := range []files.File{{ID: "other", TenantID: "tenant"}, {ID: "f", TenantID: "other"}} {
		store.file = wrong
		got, err := actions.read(t.Context(), "tenant", actor, query)
		if apperror.CodeOf(err) != "backend.knowledge.file_scope_mismatch" || got != (runtimeext.KnowledgeFileEvidence{}) {
			t.Fatalf("foreign metadata returned: %+v %v", got, err)
		}
	}
	store.actor = files.Authority{}
	request := runtimeext.KnowledgeFileBindingRequest{FileID: "f", Owner: "desk", ResourceType: "work_order", ResourceID: "42", FieldKey: "photo_id"}
	wantBinding := files.Binding{Owner: "desk", ResourceType: "work_order", ResourceID: "42", FieldKey: "photo_id"}
	store.err = &files.Error{Class: files.ErrorClassForbidden, Code: "knowledge.file_binding_denied"}
	err = actions.bind(t.Context(), "tenant", actor, request)
	if apperror.KindOf(err) != apperror.KindForbidden || store.actor != want || store.binding != wantBinding {
		t.Fatalf("binding authority=%+v resource=%+v err=%v", store.actor, store.binding, err)
	}
}
