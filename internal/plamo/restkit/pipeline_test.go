package restkit_test

import (
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ensoria/ensoria-template/internal/plamo/restkit"
)

var _ = Describe("TimeoutResponse", func() {
	It("answers 503 with the shared error envelope", func() {
		res := restkit.TimeoutResponse()

		Expect(res.Code).To(Equal(http.StatusServiceUnavailable))
		Expect(res.Body).To(Equal(&restkit.ErrorEnvelope{Error: restkit.ErrorDetail{
			Code:    restkit.TimeoutCode,
			Message: "the request did not complete in time",
		}}))
	})

	// A client tells the two apart by the code: unavailable invites a retry,
	// and a timeout does not, since the handler may still finish.
	It("is told apart from an unavailable dependency by its code", func() {
		timeout := restkit.TimeoutResponse().Body.(*restkit.ErrorEnvelope)
		unavailable := restkit.UnavailableResponse().Body.(*restkit.ErrorEnvelope)

		Expect(timeout.Error.Code).NotTo(Equal(unavailable.Error.Code))
		Expect(timeout.Error.Message).NotTo(Equal(unavailable.Error.Message))
	})
})

var _ = Describe("UnsupportedMediaTypeResponse", func() {
	It("answers 415 with the shared error envelope", func() {
		res := restkit.UnsupportedMediaTypeResponse()

		Expect(res.Code).To(Equal(http.StatusUnsupportedMediaType))
		Expect(res.Body).To(Equal(&restkit.ErrorEnvelope{Error: restkit.ErrorDetail{
			Code:    restkit.UnsupportedMediaTypeCode,
			Message: "the request body is not in a media type this endpoint accepts",
		}}))
	})

	// The pipeline adds the list of accepted types itself; a header put here
	// would be one more spelling for it to reconcile.
	It("carries no headers of its own", func() {
		res := restkit.UnsupportedMediaTypeResponse()

		Expect(res.AddHeaders).To(BeEmpty())
		Expect(res.ReplaceHeaders).To(BeEmpty())
	})
})
