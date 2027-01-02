package composition

import (
	"context"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-knowledge-sdk/files"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
)

// KnowledgeFileStore is the subset of the file service available to Actions.
// Upload and download remain behind their respective application policies.
type KnowledgeFileStore interface {
	Get(context.Context, files.Authority, string) (files.File, error)
	Bind(context.Context, files.Authority, string, files.Binding) error
}

type knowledgeFileActions struct {
	runtimeID string
	store     KnowledgeFileStore
}

func (a knowledgeFileActions) authority(tenant string, actor runtimeext.Principal) files.Authority {
	return files.Authority{RuntimeID: a.runtimeID, TenantID: tenant, SubjectID: actor.UserID}
}

func (a knowledgeFileActions) read(ctx context.Context, tenant string, actor runtimeext.Principal, request runtimeext.KnowledgeFileReadRequest) (runtimeext.KnowledgeFileEvidence, error) {
	value, err := a.store.Get(ctx, a.authority(tenant, actor), request.FileID)
	if err != nil {
		return runtimeext.KnowledgeFileEvidence{}, apperror.FromError(apperror.KindOf(err), err)
	}
	if value.ID != request.FileID || value.TenantID != tenant {
		return runtimeext.KnowledgeFileEvidence{}, apperror.New(apperror.KindForbidden, "backend.knowledge.file_scope_mismatch", nil, nil)
	}
	return runtimeext.KnowledgeFileEvidence{
		ID: value.ID, TenantID: value.TenantID, CreatedBy: value.CreatedBy, Filename: value.Filename,
		ContentType: value.ContentType, SizeBytes: value.SizeBytes, SHA256: value.SHA256,
	}, nil
}

func (a knowledgeFileActions) bind(ctx context.Context, tenant string, actor runtimeext.Principal, request runtimeext.KnowledgeFileBindingRequest) error {
	err := a.store.Bind(ctx, a.authority(tenant, actor), request.FileID, files.Binding{
		Owner: request.Owner, ResourceType: request.ResourceType, ResourceID: request.ResourceID, FieldKey: request.FieldKey,
	})
	if err != nil {
		return apperror.FromError(apperror.KindOf(err), err)
	}
	return nil
}
