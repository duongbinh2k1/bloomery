package api

import (
	"context"
	"errors"
	"log/slog"

	"connectrpc.com/connect"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	"github.com/duongbinh2k1/bloomery/internal/runnerapi"
)

// reasonNotFound is the ErrorDetail reason for resource.ErrNotFound.
const reasonNotFound = "NOT_FOUND"

// toConnectError maps service errors to Connect codes with ErrorDetail
// messages (DESIGN §24). Unexpected errors are logged and returned as
// Internal without their text, which may contain internal details.
func toConnectError(ctx context.Context, log *slog.Logger, err error) error {
	var ae *resource.AdmissionError
	switch {
	case errors.As(err, &ae):
		cerr := connect.NewError(admissionCode(ae.Reason), errors.New(ae.Error()))
		for _, p := range ae.Problems {
			addDetail(cerr, &bloomeryv1.ErrorDetail{Reason: string(ae.Reason), Field: p.Path, Message: p.Message})
		}
		for _, v := range ae.Violations {
			addDetail(cerr, &bloomeryv1.ErrorDetail{
				Reason: string(ae.Reason), Field: "spec", PolicyField: v.Field, Layer: v.Layer, Message: v.String(),
			})
		}
		return cerr
	case errors.Is(err, resource.ErrNotFound):
		cerr := connect.NewError(connect.CodeNotFound, err)
		addDetail(cerr, &bloomeryv1.ErrorDetail{Reason: reasonNotFound, Message: err.Error()})
		return cerr
	case errors.Is(err, runnerapi.ErrLeaseLost):
		return connect.NewError(connect.CodeFailedPrecondition, err)
	case errors.Is(err, runnerapi.ErrUnauthenticated):
		return connect.NewError(connect.CodeUnauthenticated, err)
	case errors.Is(err, context.Canceled):
		return connect.NewError(connect.CodeCanceled, err)
	case errors.Is(err, context.DeadlineExceeded):
		return connect.NewError(connect.CodeDeadlineExceeded, err)
	default:
		log.ErrorContext(ctx, "request failed", "error", err)
		return connect.NewError(connect.CodeInternal, errors.New("internal error"))
	}
}

func admissionCode(r resource.Reason) connect.Code {
	switch r {
	case resource.ReasonInvalid:
		return connect.CodeInvalidArgument
	case resource.ReasonForbidden:
		return connect.CodePermissionDenied
	default: // policy violation, missing reference, conflict
		return connect.CodeFailedPrecondition
	}
}

func addDetail(cerr *connect.Error, d *bloomeryv1.ErrorDetail) {
	if detail, err := connect.NewErrorDetail(d); err == nil {
		cerr.AddDetail(detail)
	}
}

func invalidArgument(field, msg string) error {
	cerr := connect.NewError(connect.CodeInvalidArgument, errors.New(field+": "+msg))
	addDetail(cerr, &bloomeryv1.ErrorDetail{Reason: string(resource.ReasonInvalid), Field: field, Message: msg})
	return cerr
}

var errNoRunners = errors.New("this server has no runner service")
