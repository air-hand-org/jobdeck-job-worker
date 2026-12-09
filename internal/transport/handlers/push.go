// Package handlers provides HTTP request handlers for the job worker.
package handlers

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/air-hand-org/jobdeck-job-worker/internal/app"
	"github.com/air-hand-org/jobdeck-job-worker/internal/transport/verification"

	"cloud.google.com/go/pubsub/v2"
	jobv1 "github.com/air-hand-org/api-contracts/packages/jobdeck/job/go/proto/v1"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/protobuf/proto"
)

type pushRequest struct {
	Message      pubsub.Message `json:"message"`
	Subscription string         `json:"subscription"`
}

// PushHandler handles Pub/Sub push requests.
type PushHandler struct {
	logger   *slog.Logger
	verifier verification.Verifier
	usecase  *app.PushUsecase
}

var _ http.Handler = (*PushHandler)(nil)

func (h *PushHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	if err := h.verifier.Verify(r); err != nil {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	var pr pushRequest
	if err := json.NewDecoder(r.Body).Decode(&pr); err != nil {
		http.Error(w, fmt.Sprintf("Could not decode body: %v", err), http.StatusBadRequest)
		return
	}

	requested := &jobv1.ExecutionRequested{}
	if err := proto.Unmarshal(pr.Message.Data, requested); err != nil {
		http.Error(w, fmt.Sprintf("Could not decode message data: %v", err), http.StatusBadRequest)
		return
	}

	// Pub/Sub authenticates at ingress, but the producer context is in the
	// wrapped message attributes, not in the push request's HTTP headers.
	ctx := propagation.TraceContext{}.Extract(r.Context(), propagation.MapCarrier(pr.Message.Attributes))
	ctx, span := otel.Tracer("job-worker/push").Start(ctx, "execution_requested.receive", trace.WithSpanKind(trace.SpanKindConsumer))
	defer span.End()

	h.logger.InfoContext(
		ctx,
		"requested id",
		"id", requested.GetExecutionId(),
	)

	if err := h.usecase.ClaimAndEnqueue(ctx, requested.GetExecutionId()); err != nil {
		span.SetStatus(codes.Error, "")
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}

	h.logger.InfoContext(
		ctx,
		"claim and enqueued",
		"id", requested.GetExecutionId(),
	)

	w.WriteHeader(http.StatusCreated)
	_, _ = fmt.Fprint(w, http.StatusText(http.StatusCreated))
}

// NewPushHandler creates a push request handler.
func NewPushHandler(usecase *app.PushUsecase, verifier verification.Verifier) *PushHandler {
	return &PushHandler{
		logger:   slog.Default(),
		verifier: verifier,
		usecase:  usecase,
	}
}
