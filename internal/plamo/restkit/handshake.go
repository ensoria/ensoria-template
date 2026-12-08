package restkit

import (
	"github.com/ensoria/rest/pkg/rest"
)

// InvalidHandshakeCode is the machine-readable code for a request to a
// WebSocket endpoint that is not a WebSocket handshake: a method other than
// GET, or the Upgrade, Connection, Sec-WebSocket-Key or Sec-WebSocket-Version
// headers missing or wrong.
const InvalidHandshakeCode = "invalid_handshake"

// invalidHandshakeMessage is what such a caller is told. It says what the
// endpoint is rather than which header was wrong: a client that speaks the
// protocol never sees it, and one that does not needs to learn that much.
const invalidHandshakeMessage = "this endpoint accepts only a WebSocket handshake"

// InvalidHandshakeResponse is the answer given to a request to a WebSocket
// endpoint that is not a WebSocket handshake.
//
// The status is the caller's to give, because the WebSocket library decides
// it: 405 for a method other than GET, 400 for anything else wrong with the
// request. The code is the same for both, since the client's mistake is the
// same — it did not start a WebSocket connection.
//
// The response names no Allow header, which HTTP requires on a 405: the
// WebSocket library adds "Allow: GET" to every failure it writes with 405.
// Written any other way with 405, it needs that header added.
func InvalidHandshakeResponse(status int) *rest.Response {
	return &rest.Response{
		Code: status,
		Body: &ErrorEnvelope{Error: ErrorDetail{
			Code:    InvalidHandshakeCode,
			Message: invalidHandshakeMessage,
		}},
	}
}
