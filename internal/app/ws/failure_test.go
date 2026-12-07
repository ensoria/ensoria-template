package ws_test

import (
	"errors"
	"fmt"
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	wsApp "github.com/ensoria/ensoria-template/internal/app/ws"
	"github.com/ensoria/ensoria-template/internal/plamo/restkit"
	"github.com/ensoria/rest/pkg/rest"
	"github.com/ensoria/websocket/pkg/wsconn"
	"github.com/ensoria/websocket/pkg/wserror"
	"github.com/ensoria/websocket/pkg/wsorigin"
)

var _ = Describe("handshakeFailure", func() {
	// Each refusal the library makes itself, as the library reports it: the
	// status it chose and the error that says why.
	DescribeTable("answers in the shared error shape the guards use",
		func(status int, err error, want *rest.Response) {
			Expect(wsApp.HandshakeFailure(upgradeRequest(), status, err)).To(Equal(want))
		},
		Entry("the origin, as the origin guard would",
			http.StatusForbidden, &wsorigin.NotAllowedError{Origin: "https://evil.example"},
			restkit.CrossOriginResponse()),
		Entry("the origin, wrapped",
			http.StatusForbidden, fmt.Errorf("upgrade: %w", &wsorigin.NotAllowedError{Origin: "https://evil.example"}),
			restkit.CrossOriginResponse()),
		// Another instance, or this one once it is back, may well accept it.
		Entry("a server shutting down",
			http.StatusServiceUnavailable, wserror.ErrShuttingDown,
			restkit.UnavailableResponse()),
		Entry("a method other than GET",
			http.StatusMethodNotAllowed, &wsconn.HandshakeError{Status: http.StatusMethodNotAllowed, Err: errors.New("method")},
			restkit.InvalidHandshakeResponse(http.StatusMethodNotAllowed)),
		Entry("a request missing what a handshake carries",
			http.StatusBadRequest, &wsconn.HandshakeError{Status: http.StatusBadRequest, Err: errors.New("upgrade token")},
			restkit.InvalidHandshakeResponse(http.StatusBadRequest)),
		// What went wrong on this side is not the caller's to see.
		Entry("a handshake this side could not complete",
			http.StatusInternalServerError, &wsconn.HandshakeError{Status: http.StatusInternalServerError, Err: errors.New("hijack")},
			restkit.InternalErrorResponse()),
		Entry("a response header the channel may not set",
			http.StatusInternalServerError, &wsconn.ResponseHeaderError{Name: "Sec-WebSocket-Accept"},
			restkit.InternalErrorResponse()),
	)
})
