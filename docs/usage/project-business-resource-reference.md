# Project business resource reference

`runtimeext.CurrentBusinessResource` is the project-facing boundary for
passing the current Runtime record to IM, Knowledge and file adapters. It
returns the scope that Runtime obtained from the authenticated Action. A
request body must not supply tenant, application, actor, role, object or
record identifiers for this purpose.

## Read the trusted scope in a Handler

```go
func referenceHandler(ctx context.Context, execution runtimeext.ActionExecution) (Reference, error) {
	resource, err := runtimeext.CurrentBusinessResource(execution)
	if err != nil {
		return Reference{}, err
	}
	return Reference{
		RuntimeID: resource.RuntimeID,
		TenantID: resource.TenantID,
		ApplicationID: resource.ApplicationID,
		ActorID: resource.ActorID,
		RoleKey: resource.RoleKey,
		Namespace: "domainry.purchase",
		ResourceType: resource.ObjectKey,
		ResourceID: resource.RecordID,
	}, nil
}
```

The project owns `Namespace` and any `FieldKey`. Runtime owns
`RuntimeID`, `TenantID`, `ApplicationID`, `ActorID`, `RoleKey`, `ObjectKey` and
`RecordID`. The project may add a field key after checking its own business
policy. A resource reference does not grant access to an attachment, message
or document. The target module must perform its own authorization with this
scope before reading data.

## Required Action shape

Use a record-scoped Handler. The Action still needs its normal permission and
the target record read scope. A reference cannot be created for a collection
Action without a current record ID.

```go
func referenceDescriptor() runtimeext.HandlerDescriptor {
	return runtimeext.HandlerDescriptor{
		ActionKey: "purchase.reference", ObjectKey: "purchase",
		Kind: runtimeext.HandlerKindRecordOperation, HandlerRevision: "1",
		InputType: "example.com/purchase.ReferenceInput",
		OutputType: "example.com/purchase.ReferenceOutput",
		ObjectCapabilities: []runtimeext.ActionObjectCapability{{
			ObjectKey: "purchase", Operations: []string{runtimeext.ObjectCapabilityGet},
		}},
	}
}
```

If the execution does not implement `BusinessResourceExecution`, Runtime
returns `backend.resource.reference_unavailable`. If any Runtime-owned scope
component is empty or invalid, it returns `backend.resource.reference_invalid`.
Cross-tenant access is rejected by the normal record authorization before the
Handler can obtain a reference.

## Runtime and Plane boundary

Runtime injects `RuntimeInstanceID` from deployment configuration and the
application key from the composition root. The Runtime testkit uses the
stable local value `runtime-testkit` when no instance ID is supplied. Plane's
`resourcecontract` package only maps these Runtime facts to module-specific
types. It must not manufacture a Runtime ID or application ID from request
data.

The project-level proof is
[`project_resource_reference_test.go`](../../runtime/bootstrap/integrationtest/project_resource_reference_test.go).
It passes spoofed scope fields in the input, confirms Runtime-owned values are
returned, and verifies a second tenant cannot reference the first tenant's
record. The Action composition list also checks this Handler through
`CheckModel` and `CheckProject`.

```sh
GOWORK=off GOPROXY=off go test -count=1 \
  -run '^TestProject(BusinessResourceComesFromRuntimeActionScope|BusinessEntrypoints/resource_reference)$' \
  ./runtime/bootstrap/integrationtest
```

This API is part of the Runtime worktree `runtimeext-v77`. It is not present
in Plane's currently selected Runtime `v0.1.390` package until that Runtime
version is published and Plane updates its dependency.
