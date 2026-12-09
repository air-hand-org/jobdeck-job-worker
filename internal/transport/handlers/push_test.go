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

	for _, parent := range []string{"00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-bbbbbbbbbbbbbbbb-01", "malformed", ""} {
		t.Run(parent, func(t *testing.T) {
			data, err := proto.Marshal(&jobv1.ExecutionRequested{ExecutionId: "fixture"})
			if err != nil {
				t.Fatal(err)
			}
			var body pushRequest
			body.Message.Data = data
			body.Message.Attributes = map[string]string{"traceparent": parent, "credential": "fixture-secret"}
			encoded, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			claimer := &captureClaimer{}
			handler := NewPushHandler(app.NewPushUsecase(claimer), verification.NewSharedTokenVerifier("fixture-token"))
			req := httptest.NewRequest(http.MethodPost, "/?token=fixture-token", bytes.NewReader(encoded))
			req.Header.Set("traceparent", "00-cccccccccccccccccccccccccccccccc-dddddddddddddddd-01")
			res := httptest.NewRecorder()
			count := len(recorder.Ended())
			handler.ServeHTTP(res, req)
			if res.Code != http.StatusCreated {
				t.Fatalf("status = %d", res.Code)
			}
			spans := recorder.Ended()[count:]
			if len(spans) != 1 {
				t.Fatalf("consumer spans = %d, want 1", len(spans))
			}
			span := spans[0]
			if span.Name() != "execution_requested.receive" || span.SpanKind() != trace.SpanKindConsumer || !claimer.span.Equal(span.SpanContext()) {
				t.Fatal("claim did not run in the fixed-name consumer span")
			}
			if len(span.Attributes()) != 0 || len(span.Events()) != 0 {
				t.Fatal("unexpected attributes or events")
			}
			if len(parent) == 55 {
				if !span.Parent().IsRemote() || span.Parent().SpanID().String() != "bbbbbbbbbbbbbbbb" || span.SpanContext().TraceID().String() != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
					t.Fatal("wrong message parent")
				}
			} else if span.Parent().IsValid() {
				t.Fatal("invalid or missing message context must start a root, not use the HTTP header")
			}
		})
	}
}
