package restkit_test

import (
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ensoria/ensoria-template/internal/plamo/restkit"
)

var _ = Describe("InvalidHandshakeResponse", func() {
	// The WebSocket library decides the status, and the client's mistake is
	// the same either way: it did not start a WebSocket connection.
	DescribeTable("keeps the status it is given, in the shared error shape",
		func(status int) {
			res := restkit.InvalidHandshakeResponse(status)

			Expect(res.Code).To(Equal(status))
			Expect(res.Body).To(Equal(&restkit.ErrorEnvelope{Error: restkit.ErrorDetail{
				Code:    restkit.InvalidHandshakeCode,
				Message: "this endpoint accepts only a WebSocket handshake",
			}}))
		},
		Entry("a method other than GET", http.StatusMethodNotAllowed),
		Entry("anything else wrong with the request", http.StatusBadRequest),
	)
})
