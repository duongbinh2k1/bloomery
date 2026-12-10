package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	bloomeryv1 "github.com/duongbinh2k1/bloomery/gen/go/bloomery/v1"
	"github.com/duongbinh2k1/bloomery/internal/policy"
	"github.com/duongbinh2k1/bloomery/internal/resource"
	api "github.com/duongbinh2k1/bloomery/pkg/resource"
)

var discard = slog.New(slog.DiscardHandler)

func details(t *testing.T, err error) []*bloomeryv1.ErrorDetail {
	t.Helper()
	var cerr *connect.Error
	require.ErrorAs(t, err, &cerr)
	var out []*bloomeryv1.ErrorDetail
	for _, d := range cerr.Details() {
		v, derr := d.Value()
		require.NoError(t, derr)
		out = append(out, v.(*bloomeryv1.ErrorDetail))
	}
	return out
}

func TestToConnectError(t *testing.T) {
	ctx := context.Background()
	violation := &resource.AdmissionError{
		Ref: "Policy project/core-gl/p", Reason: resource.ReasonPolicyViolation,
		Violations: []policy.Violation{{Field: "agent.maxTurns", Layer: "project/core-gl", Value: int64(60), Limit: int64(40), LimitLayer: "unit/dev-center", Op: "ceiling"}},
	}
	tests := []struct {
		name string
		err  error
		code connect.Code
		want []*bloomeryv1.ErrorDetail
	}{
		{
			name: "policy violation names field and layer",
			err:  fmt.Errorf("apply: %w", violation),
			code: connect.CodeFailedPrecondition,
			want: []*bloomeryv1.ErrorDetail{{
				Reason: "POLICY_VIOLATION", Field: "spec", PolicyField: "agent.maxTurns", Layer: "project/core-gl",
				Message: "agent.maxTurns: project/core-gl sets 60, looser than 40 set by unit/dev-center (ceiling)",
			}},
		},
		{
			name: "invalid with one detail per problem",
			err: &resource.AdmissionError{Ref: "Workflow project/p/w", Reason: resource.ReasonInvalid, Problems: []resource.Problem{
				{Path: "spec.start", Message: "missing"}, {Path: "spec.nodes.a.next", Message: "dangling"},
			}},
			code: connect.CodeInvalidArgument,
			want: []*bloomeryv1.ErrorDetail{
				{Reason: "INVALID", Field: "spec.start", Message: "missing"},
				{Reason: "INVALID", Field: "spec.nodes.a.next", Message: "dangling"},
			},
		},
		{
			name: "forbidden",
			err:  &resource.AdmissionError{Reason: resource.ReasonForbidden, Problems: []resource.Problem{{Message: "no"}}},
			code: connect.CodePermissionDenied,
			want: []*bloomeryv1.ErrorDetail{{Reason: "FORBIDDEN", Message: "no"}},
		},
		{
			name: "not found",
			err:  fmt.Errorf("Unit org/x: %w", resource.ErrNotFound),
			code: connect.CodeNotFound,
			want: []*bloomeryv1.ErrorDetail{{Reason: "NOT_FOUND", Message: "Unit org/x: resource not found"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := toConnectError(ctx, discard, tt.err)
			require.Equal(t, tt.code, connect.CodeOf(err))
			got := details(t, err)
			require.Len(t, got, len(tt.want))
			for i := range tt.want {
				require.Equal(t, tt.want[i].String(), got[i].String())
			}
		})
	}
}

func TestToConnectErrorHidesInternalErrors(t *testing.T) {
	err := toConnectError(context.Background(), discard, errors.New("dial postgres://user:secret@db"))
	require.Equal(t, connect.CodeInternal, connect.CodeOf(err))
	require.NotContains(t, err.Error(), "secret")
}

func TestPageToken(t *testing.T) {
	after := [3]string{"Unit", "unit/a", "b"}
	got, err := decodePageToken(encodePageToken(after))
	require.NoError(t, err)
	require.Equal(t, after, got)

	got, err = decodePageToken("")
	require.NoError(t, err)
	require.Equal(t, [3]string{}, got)

	_, err = decodePageToken("not base64!")
	require.Error(t, err)
}

func TestProtoRoundTrip(t *testing.T) {
	spec, err := structpb.NewStruct(map[string]any{"mandatory": map[string]any{"agent": map[string]any{"maxTurns": 40}}})
	require.NoError(t, err)
	in := &bloomeryv1.Resource{
		ApiVersion: api.APIVersion, Kind: api.KindPolicy,
		Metadata: &bloomeryv1.Metadata{Name: "p", Scope: "org", Labels: map[string]string{"a": "b"}},
		Spec:     spec,
	}
	obj, err := fromProto(in)
	require.NoError(t, err)
	require.JSONEq(t, `{"mandatory":{"agent":{"maxTurns":40}}}`, string(obj.Spec))

	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	out, err := toProto(resource.Stored{Object: obj, ID: "id-1", Generation: 3, CreatedAt: now, UpdatedAt: now})
	require.NoError(t, err)
	require.Equal(t, in.GetSpec().AsMap(), out.GetSpec().AsMap())
	require.EqualValues(t, 3, out.GetStatus().GetGeneration())
	require.Equal(t, map[string]string{"a": "b"}, out.GetMetadata().GetLabels())

	empty, err := fromProto(&bloomeryv1.Resource{Kind: api.KindUnit})
	require.NoError(t, err)
	require.JSONEq(t, `{}`, string(empty.Spec))
}

func TestExplainProtoIsSorted(t *testing.T) {
	eff, err := policy.DefaultRegistry().Merge([]policy.Layer{{Name: "org", Body: api.PolicyBody{
		Mandatory: map[string]any{"agent": map[string]any{"maxTurns": 40, "allowedHarnesses": []any{"mock"}}},
		Defaults:  map[string]any{"task": map[string]any{"timeoutMinutes": 30}},
	}}})
	require.NoError(t, err)

	resp, err := explainProto(eff)

	require.NoError(t, err)
	var fields []string
	for _, f := range resp.GetFields() {
		fields = append(fields, f.GetField())
	}
	require.Equal(t, []string{"agent.allowedHarnesses", "agent.maxTurns", "task.timeoutMinutes"}, fields)
	require.InDelta(t, 40.0, resp.GetFields()[1].GetMandatory().GetNumberValue(), 0)
	require.Nil(t, resp.GetFields()[2].GetMandatory())
	require.Equal(t, "mock", resp.GetFields()[0].GetValue().GetListValue().GetValues()[0].GetStringValue())
}
