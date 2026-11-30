package monitoringmodel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"

	"github.com/domainry/domainry-foundation/entityid"
	"github.com/domainry/domainry-foundation/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	RuntimePublicationExecuteOperation = "runtime.publication.execute"
	RuntimePublicationSpanKind         = "runtime"
	runtimePublicationExecutionPrefix  = "rtpub"
)

var runtimeTraceErrorCodePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

func RuntimePublicationExecutionID(workspaceID, messageID string) (string, error) {
	return entityid.Derive(runtimePublicationExecutionPrefix, "runtime.publication.trace", strings.TrimSpace(workspaceID), strings.TrimSpace(messageID))
}

func ValidateRuntimePublicationExecutionID(executionID string) error {
	return entityid.Validate(runtimePublicationExecutionPrefix, strings.TrimSpace(executionID))
}

func RuntimePublicationContentReference(executionID string) string {
	digest := sha256.Sum256([]byte(strings.TrimSpace(executionID)))
	return "runtime_publication:" + hex.EncodeToString(digest[:])
}

func StartRuntimePublicationSpan(ctx context.Context, link telemetry.AsyncLink, executionID string, attempt int64) (context.Context, trace.Span) {
	return telemetry.StartAsyncSpan(ctx, "domainry.runtime.worker", RuntimePublicationExecuteOperation, link,
		trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(
			attribute.String("domainry.owner", "runtime"),
			attribute.String("domainry.module", "runtime"),
			attribute.String("domainry.operation.key", RuntimePublicationExecuteOperation),
			attribute.String("domainry.operation.kind", "publication"),
			attribute.String("domainry.span.kind", RuntimePublicationSpanKind),
			attribute.String("domainry.execution_id", strings.TrimSpace(executionID)),
			attribute.String("domainry.content.reference", RuntimePublicationContentReference(executionID)),
			attribute.Int64("domainry.attempt", attempt),
		),
	)
}

func FinishRuntimePublicationSpan(span trace.Span, outcome string, err error) {
	if span == nil {
		return
	}
	outcome = strings.TrimSpace(outcome)
	if outcome == "" {
		outcome = "error"
	}
	if err != nil || outcome == "dead_letter" {
		code := RuntimeTraceErrorCode(err)
		if outcome == "dead_letter" && err == nil {
			code = "runtime.publication_dead_letter"
		}
		span.SetStatus(codes.Error, code)
		span.SetAttributes(
			attribute.String("domainry.error.code", code),
			attribute.String("domainry.error.kind", "publication_handoff"),
		)
	}
	span.SetAttributes(attribute.String("domainry.outcome", outcome))
	span.End()
}

func RuntimeTraceErrorCode(err error) string {
	const fallback = "runtime.publication_execute_failed"
	if err == nil {
		return fallback
	}
	var coded interface{ ErrorCode() string }
	if errors.As(err, &coded) {
		candidate := strings.TrimSpace(coded.ErrorCode())
		if runtimeTraceErrorCodePattern.MatchString(candidate) {
			return candidate
		}
	}
	return fallback
}
