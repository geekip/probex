package agent

import (
	"context"
	"probex/internal/files"
	"probex/internal/tunnel"
)

func (s *session) proxyFile(ctx context.Context, stream *tunnel.Stream) error {
	defer stream.Close()
	s.fileMu.Lock()
	if s.fileService == nil {
		s.fileService = files.New()
	}
	service := s.fileService
	s.fileMu.Unlock()
	if err := service.Serve(ctx, stream); err != nil {
		return err
	}
	return stream.CloseWrite()
}
