package ws_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	wsApp "github.com/ensoria/ensoria-template/internal/app/ws"
	"github.com/ensoria/ensoria-template/internal/middleware"
	"github.com/ensoria/ensoria-template/internal/plamo/wskit"
	"github.com/ensoria/rest/pkg/rest"
	"github.com/ensoria/websocket/pkg/wsconfig"
	"github.com/ensoria/websocket/pkg/wsconn"
	"github.com/ensoria/websocket/pkg/wsorigin"
)

// configured builds a typed channel on path whose Configure applies adjust
// (test helper).
func configured(path string, adjust func(*wsconfig.Module)) *wskit.Module {
	return wskit.NewModule(&wskit.Channel{Path: path, Configure: adjust})
}

// raw builds a raw channel on path from a module adjust has changed (test
// helper).
func raw(path string, adjust func(*wsconfig.Module)) *wskit.Module {
	m := wsconfig.NewDefaultModule(path)
	adjust(m)
	return wskit.Raw(m, nil)
}

// buildRouter builds a router for modules in a deployment that names one
// other origin, the case in which an overwritten setting would matter.
func buildRouter(modules ...*wskit.Module) error {
	_, err := wsApp.CreateWSRouter(modules, allowingVerifier{},
		middleware.ParseOrigins("https://app.example.test"), nil, nil, nil)
	return err
}

func failWith(*rest.Request, int, error) *rest.Response { return nil }

var _ = Describe("CreateWSRouter and what a channel sets on its Upgrader", func() {
	// ⚠ Which sites may open a channel is CORS_ALLOW_ORIGIN, shared with CORS
	// and the cross-origin check. A channel's own setting would be overwritten,
	// and refusing it says so at startup instead of discarding it silently.
	DescribeTable("refuses a channel that sets Upgrader.Origin",
		func(module *wskit.Module) {
			err := buildRouter(module)

			Expect(err).To(MatchError(ContainSubstring(`"/ws/one"`)))
			Expect(err).To(MatchError(ContainSubstring("Upgrader.Origin")))
			Expect(err).To(MatchError(ContainSubstring("CORS_ALLOW_ORIGIN")))
		},
		Entry("an origin listed", configured("/ws/one", func(m *wsconfig.Module) {
			m.Upgrader.Origin.Allowed = []string{"https://app.example.test"}
		})),
		Entry("every origin", configured("/ws/one", func(m *wsconfig.Module) {
			m.Upgrader.Origin.AllowAny = true
		})),
		Entry("a rule of its own", configured("/ws/one", func(m *wsconfig.Module) {
			m.Upgrader.Origin.AlsoAllow = func(*rest.Request) bool { return true }
		})),
		Entry("a raw channel", raw("/ws/one", func(m *wsconfig.Module) {
			m.Upgrader.Origin = wsorigin.Policy{Allowed: []string{"https://app.example.test"}}
		})),
	)

	// The guards in front of every channel answer their refusals one way, and
	// the library's own refusals have to match them.
	DescribeTable("refuses a channel that sets Upgrader.FailureResponse",
		func(module *wskit.Module) {
			err := buildRouter(module)

			Expect(err).To(MatchError(ContainSubstring(`"/ws/one"`)))
			Expect(err).To(MatchError(ContainSubstring("Upgrader.FailureResponse")))
		},
		Entry("a typed channel", configured("/ws/one", func(m *wsconfig.Module) {
			m.Upgrader.FailureResponse = failWith
		})),
		Entry("a raw channel", raw("/ws/one", func(m *wsconfig.Module) {
			m.Upgrader.FailureResponse = failWith
		})),
	)

	It("reports every channel and both settings at once", func() {
		err := buildRouter(
			configured("/ws/one", func(m *wsconfig.Module) { m.Upgrader.Origin.AllowAny = true }),
			configured("/ws/two", func(m *wsconfig.Module) { m.Upgrader.FailureResponse = failWith }),
			configured("/ws/three", func(m *wsconfig.Module) { m.Upgrader.Origin.AllowAny = true }),
		)

		Expect(err).To(MatchError(ContainSubstring(`"/ws/one", "/ws/three" set Upgrader.Origin`)))
		Expect(err).To(MatchError(ContainSubstring(`"/ws/two" set Upgrader.FailureResponse`)))
	})

	It("leaves the Upgrader's other settings to the channel", func() {
		module := configured("/ws/one", func(m *wsconfig.Module) {
			m.Upgrader.ReadBufferSize = 4096
			m.Upgrader.Subprotocols = []string{"chat.v1"}
			m.Upgrader.Compression = wsconn.Compression{Enabled: true}
		})

		Expect(buildRouter(module)).To(Succeed())
	})
})
