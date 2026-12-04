package http

import (
	"errors"
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ensoria/rest/pkg/pipeline"
	"github.com/ensoria/rest/pkg/rest"
	"github.com/ensoria/websocket/pkg/wsconfig"
	"github.com/ensoria/websocket/pkg/wsorigin"
	"github.com/ensoria/websocket/pkg/wsrouter"
)

const (
	muxHTTPPath = "/things"
	muxWSPath   = "/ws/things"
)

// okController answers every request with 200 and nothing else.
type okController struct{}

func (okController) Handle(*rest.Request) *rest.Response {
	return &rest.Response{Code: http.StatusOK}
}

// muxRouter is a router with one channel at muxWSPath, adjusted by adjust.
func muxRouter(adjust func(*wsconfig.Module)) *wsrouter.Router {
	module := wsconfig.NewDefaultModule(muxWSPath)
	if adjust != nil {
		adjust(module)
	}
	return &wsrouter.Router{Modules: []*wsconfig.Module{module}}
}

// statusAt is the status mux answers a plain GET to path with.
func statusAt(mux *http.ServeMux, path string) int {
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec.Code
}

var _ = Describe("newMux", func() {
	It("serves the HTTP endpoints and the WebSocket channels from the one mux", func() {
		httpPipeline := &pipeline.HTTP{Modules: []*rest.Module{{Path: muxHTTPPath, Get: okController{}}}}

		mux, err := newMux(httpPipeline, muxRouter(nil))

		Expect(err).NotTo(HaveOccurred())
		Expect(statusAt(mux, muxHTTPPath)).To(Equal(http.StatusOK))
		// A plain GET is not a handshake: the channel answers it, rather than
		// the mux saying nothing is there.
		Expect(statusAt(mux, muxWSPath)).To(Equal(http.StatusBadRequest))
	})

	// The router registers no channel at all when one fails, so ignoring the
	// failure would leave every channel answering 404, with nothing said at
	// startup.
	It("fails when a WebSocket channel is configured in a way that can never work", func() {
		router := muxRouter(func(m *wsconfig.Module) {
			// A browser sends the host in lowercase, so this matches nothing.
			m.Upgrader.Origin.Allowed = []string{"https://App.Example.com"}
		})

		mux, err := newMux(&pipeline.HTTP{}, router)

		Expect(mux).To(BeNil())
		var invalid *wsorigin.InvalidEntryError
		Expect(errors.As(err, &invalid)).To(BeTrue(), "%v", err)
		Expect(err.Error()).To(ContainSubstring(muxWSPath))
	})
})
