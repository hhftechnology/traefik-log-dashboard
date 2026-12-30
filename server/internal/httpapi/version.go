package httpapi

import (
	"context"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/buildinfo"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
)

// GetVersion serves GET /api/v1/version: the release the build embedded and
// the contract version, and nothing else (#227). It is public (decision P7):
// a client checks compatibility with it before it signs in, and it holds no
// setting, path, address or credential. The source revision is printed by
// "dashboard version".
func (s *apiServer) GetVersion(ctx context.Context, _ gen.GetVersionRequestObject) (gen.GetVersionResponseObject, error) {
	return gen.GetVersion200JSONResponse{
		Body:    gen.Version{Version: buildinfo.Get().Version, ApiVersion: APIVersion},
		Headers: gen.GetVersion200ResponseHeaders{XRequestId: RequestIDFrom(ctx)},
	}, nil
}
