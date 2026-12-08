package ws

import (
	"errors"
	"net/http"

	"github.com/ensoria/ensoria-template/internal/plamo/restkit"
	"github.com/ensoria/rest/pkg/rest"
	"github.com/ensoria/websocket/pkg/wserror"
	"github.com/ensoria/websocket/pkg/wsorigin"
)

// handshakeFailure answers a handshake the WebSocket library refuses itself,
// after every guard in front of the channel has let it through, in the shared
// error shape the guards answer with. A client then reads one shape whichever
// check refused it:
//
//   - 403 cross_origin_denied: the origin, refused by the library's own check.
//     The upgrade-origin guard refuses the same handshakes first with the same
//     response, so this is reached only if the guard is not there;
//   - 503 unavailable: the server is shutting down, and the same handshake to
//     another instance, or to this one once it is back, may well succeed;
//   - 500 internal_error: this side could not complete the handshake;
//   - 400 or 405 invalid_handshake: the request is not a WebSocket handshake.
//     The status is the library's: 405 for a method other than GET, 400 for
//     anything else. The library adds "Allow: GET" to the 405 itself, so the
//     response built here names no header.
//
// The cause is read from the error where the library gives one, and the status
// decides the rest.
func handshakeFailure(_ *rest.Request, status int, err error) *rest.Response {
	var notAllowed *wsorigin.NotAllowedError
	switch {
	case errors.As(err, &notAllowed):
		return restkit.CrossOriginResponse()
	case errors.Is(err, wserror.ErrShuttingDown):
		return restkit.UnavailableResponse()
	case status >= http.StatusInternalServerError:
		return restkit.InternalErrorResponse()
	default:
		return restkit.InvalidHandshakeResponse(status)
	}
}
