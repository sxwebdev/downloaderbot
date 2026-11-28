package api

import (
	"testing"

	"github.com/tkcrm/mx/logger"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/sxwebdev/downloaderbot/internal/config"
	"github.com/sxwebdev/downloaderbot/internal/services/parser"
	"github.com/sxwebdev/downloaderbot/pb"
)

func TestGetMedia_LinkRejections(t *testing.T) {
	t.Parallel()

	ps, err := parser.New(logger.Default(), &config.Config{EnabledProviders: []string{"instagram"}})
	if err != nil {
		t.Fatalf("parser.New: %v", err)
	}
	srv := NewBotGrpcServer(ps)

	tests := []struct {
		name     string
		url      string
		wantCode codes.Code
		wantMsg  string
	}{
		{"disabled provider", "https://www.pornhub.com/view_video.php?viewkey=1", codes.FailedPrecondition, "provider pornhub is disabled"},
		{"unknown site", "https://example.com/v/1", codes.InvalidArgument, "this link is not supported"},
	}
	for _, tc := range tests {
		_, err := srv.GetMedia(t.Context(), &pb.GetMediaRequest{Url: tc.url})
		st, ok := status.FromError(err)
		if !ok || st.Code() != tc.wantCode || st.Message() != tc.wantMsg {
			t.Errorf("%s: err = %v, want %s %q", tc.name, err, tc.wantCode, tc.wantMsg)
		}
	}
}
