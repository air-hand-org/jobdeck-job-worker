package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/air-hand-org/jobdeck-job-worker/internal/app"
	"github.com/air-hand-org/jobdeck-job-worker/internal/transport/verification"

	jobv1 "github.com/air-hand-org/api-contracts/packages/jobdeck/job/go/proto/v1"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/protobuf/proto"
)

type captureClaimer struct{ span trace.SpanContext }

func (c *captureClaimer) ClaimAndEnqueue(ctx context.Context, _ string) error {
	c.span = trace.SpanContextFromContext(ctx)
	return nil
}

func TestPushStartsConsumerSpan(t *testing.T) {
	old := otel.GetTracerProvider()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	otel.SetTracerProvider(provider)
	t.Cleanup(func() { otel.SetTracerProvider(old); _ = provider.Shutdown(context.Background()) })

	for _, tc := range []struct{ name, parent, parentID string }{
		{"valid", "00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-bbbbbbbbbbbbbbbb-01", "bbbbbbbbbbbbbbbb"},
		{"malformed", "malformed", "0000000000000000"},
		{"missing", "", "0000000000000000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := proto.Marshal(&jobv1.ExecutionRequested{ExecutionId: "fixture"})
			require.NoError(t, err)
			var body pushRequest
			body.Message.Data = data
			body.Message.Attributes = map[string]string{"traceparent": tc.parent, "credential": "fixture-secret"}
			encoded, err := json.Marshal(body)
			require.NoError(t, err)
			claimer := &captureClaimer{}
			handler := NewPushHandler(app.NewPushUsecase(claimer), verification.NewSharedTokenVerifier("fixture-token"))
			req := httptest.NewRequest(http.MethodPost, "/?token=fixture-token", bytes.NewReader(encoded))
			req.Header.Set("traceparent", "00-cccccccccccccccccccccccccccccccc-dddddddddddddddd-01")
			res := httptest.NewRecorder()
			count := len(recorder.Ended())
			handler.ServeHTTP(res, req)
			require.Equal(t, http.StatusCreated, res.Code)
			spans := recorder.Ended()[count:]
			require.Len(t, spans, 1)
			span := spans[0]
			require.Equal(t, "execution_requested.receive", span.Name())
			require.Equal(t, trace.SpanKindConsumer, span.SpanKind())
			require.True(t, claimer.span.Equal(span.SpanContext()))
			require.Empty(t, span.Attributes())
			require.Empty(t, span.Events())
			require.Equal(t, tc.parentID, span.Parent().SpanID().String())
			if tc.name == "valid" {
				require.True(t, span.Parent().IsRemote())
				require.Equal(t, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", span.SpanContext().TraceID().String())
			}
		})
	}
}
