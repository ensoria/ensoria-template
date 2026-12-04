package wskit_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ensoria/ensoria-template/internal/plamo/authkit"
	"github.com/ensoria/ensoria-template/internal/plamo/vkit"
	"github.com/ensoria/ensoria-template/internal/plamo/wskit"
	"github.com/ensoria/rest/pkg/rest"
	"github.com/ensoria/validator/pkg/rule"
	"github.com/ensoria/websocket/pkg/wsconfig"
	"github.com/ensoria/websocket/pkg/wserror"
	"github.com/ensoria/websocket/pkg/wsevent"
	"github.com/ensoria/websocket/pkg/wsserver"
)

const (
	testPath    = "/ws/test"
	testTimeout = 5 * time.Second
)

// echo is the message type these specs exchange.
type echo struct {
	Message string `json:"message"`
}

// reply is the declared server-to-client message.
var reply = wskit.Send[echo]("test.echo_reply", wskit.SendOpts{Summary: "Echo reply"})

// envelope is the decoded wire form, for asserting on what actually crossed.
type envelope struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

// serve boots a server for the module and returns a connected client.
// header is sent with the upgrade request, which is where a client states its
// language preference.
func serve(module *wskit.Module, header http.Header) (*websocket.Conn, func()) {
	GinkgoHelper()
	srv, err := wsserver.New(module.RuntimeModule())
	Expect(err).NotTo(HaveOccurred())
	mux := http.NewServeMux()
	mux.HandleFunc(testPath, srv.Handler())
	ts := httptest.NewServer(mux)

	cli, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+testPath, header)
	Expect(err).NotTo(HaveOccurred())

	return cli, func() {
		_ = cli.Close()
		ts.Close()
	}
}

// send writes a raw frame, for the specs that need a malformed one.
func send(cli *websocket.Conn, raw string) {
	GinkgoHelper()
	Expect(cli.WriteMessage(websocket.TextMessage, []byte(raw))).To(Succeed())
}

// nextEnvelope reads the next frame and decodes its envelope.
func nextEnvelope(cli *websocket.Conn) envelope {
	GinkgoHelper()
	Expect(cli.SetReadDeadline(time.Now().Add(testTimeout))).To(Succeed())
	_, data, err := cli.ReadMessage()
	Expect(err).NotTo(HaveOccurred())
	var env envelope
	Expect(json.Unmarshal(data, &env)).To(Succeed())
	return env
}

// errorPayload reads the next frame and decodes it as an error message.
func errorPayload(cli *websocket.Conn) *wskit.ErrorPayload {
	GinkgoHelper()
	env := nextEnvelope(cli)
	Expect(env.Type).To(Equal(wskit.ErrorMessageName))
	var payload wskit.ErrorPayload
	Expect(json.Unmarshal(env.Data, &payload)).To(Succeed())
	return &payload
}

// echoChannel declares a channel that echoes back what it receives, applying any
// per-spec adjustments first.
func echoChannel(adjust func(*wskit.Channel)) *wskit.Module {
	channel := &wskit.Channel{
		Path: testPath,
		Receive: []*wskit.Receiver{
			wskit.Receive[echo]("test.echo", wskit.ReceiveOpts{
				BodyRules: []*rule.RuleSet{
					{Field: "message", Rules: []rule.Rule{vkit.Required()}},
				},
			}, func(ctx context.Context, event *wsevent.Message, msg *echo) error {
				return reply.Send(ctx, event.Conn, &echo{Message: msg.Message})
			}),
		},
		Send: []wskit.DocumentedMessage{reply},
		// The heartbeat would interleave pings with the frames under test.
		Configure: func(m *wsconfig.Module) { m.Heartbeat.Disable = true },
	}
	if adjust != nil {
		adjust(channel)
	}
	return wskit.NewModule(channel)
}

var _ = Describe("dispatch", func() {
	It("routes a declared message to its handler and replies in the envelope", func() {
		cli, cleanup := serve(echoChannel(nil), nil)
		defer cleanup()

		send(cli, `{"type":"test.echo","data":{"message":"hi"}}`)

		env := nextEnvelope(cli)
		Expect(env.Type).To(Equal("test.echo_reply"))
		var payload echo
		Expect(json.Unmarshal(env.Data, &payload)).To(Succeed())
		Expect(payload.Message).To(Equal("hi"))
	})

	It("gives the handler the decoded payload, not the envelope", func() {
		var got *echo
		module := echoChannel(func(c *wskit.Channel) {
			c.Receive = []*wskit.Receiver{
				wskit.Receive[echo]("test.echo", wskit.ReceiveOpts{},
					func(ctx context.Context, event *wsevent.Message, msg *echo) error {
						got = msg
						return reply.Send(ctx, event.Conn, msg)
					}),
			}
		})
		cli, cleanup := serve(module, nil)
		defer cleanup()

		send(cli, `{"type":"test.echo","data":{"message":"decoded"}}`)
		nextEnvelope(cli)

		Expect(got).NotTo(BeNil())
		Expect(got.Message).To(Equal("decoded"))
	})

	It("accepts a message that carries no payload", func() {
		// {"type": "app.ping"} is a normal thing to send, and omitting an empty
		// data member is the natural way to write it.
		module := echoChannel(func(c *wskit.Channel) {
			c.Receive = []*wskit.Receiver{
				wskit.Receive[struct{}]("test.ping", wskit.ReceiveOpts{},
					func(ctx context.Context, event *wsevent.Message, _ *struct{}) error {
						return reply.Send(ctx, event.Conn, &echo{Message: "pong"})
					}),
			}
		})
		cli, cleanup := serve(module, nil)
		defer cleanup()

		send(cli, `{"type":"test.ping"}`)

		Expect(nextEnvelope(cli).Type).To(Equal("test.echo_reply"))
	})

	Describe("a message the client got wrong", func() {
		It("answers an unknown type with an error and keeps the connection", func() {
			cli, cleanup := serve(echoChannel(nil), nil)
			defer cleanup()

			send(cli, `{"type":"test.nope","data":{}}`)

			payload := errorPayload(cli)
			Expect(payload.Code).To(Equal(wskit.CodeUnknownMessageType))
			Expect(payload.MessageType).To(Equal("test.nope"))

			// The connection has to survive: one bad message from a buggy client
			// should not cost it every other message on the socket.
			send(cli, `{"type":"test.echo","data":{"message":"still here"}}`)
			Expect(nextEnvelope(cli).Type).To(Equal("test.echo_reply"))
		})

		It("answers a frame that is not an envelope", func() {
			cli, cleanup := serve(echoChannel(nil), nil)
			defer cleanup()

			send(cli, `not json at all`)

			Expect(errorPayload(cli).Code).To(Equal(wskit.CodeNotParsable))
		})

		It("answers an envelope with no type", func() {
			cli, cleanup := serve(echoChannel(nil), nil)
			defer cleanup()

			send(cli, `{"data":{"message":"hi"}}`)

			Expect(errorPayload(cli).Code).To(Equal(wskit.CodeNotParsable))
		})

		It("names the offending field when the payload breaks its rules", func() {
			cli, cleanup := serve(echoChannel(nil), nil)
			defer cleanup()

			send(cli, `{"type":"test.echo","data":{"message":""}}`)

			payload := errorPayload(cli)
			Expect(payload.Code).To(Equal(wskit.CodeValidationFailed))
			Expect(payload.MessageType).To(Equal("test.echo"))
			Expect(payload.FieldErrors).To(HaveLen(1))
			Expect(payload.FieldErrors[0].Field).To(Equal("message"))
			Expect(payload.FieldErrors[0].Code).To(Equal("str_not_empty"))
			Expect(payload.FieldErrors[0].Message).To(Equal("this field is required"))
		})

		It("never lets an invalid payload reach the handler", func() {
			called := false
			module := echoChannel(func(c *wskit.Channel) {
				c.Receive = []*wskit.Receiver{
					wskit.Receive[echo]("test.echo", wskit.ReceiveOpts{
						BodyRules: []*rule.RuleSet{
							{Field: "message", Rules: []rule.Rule{vkit.Required()}},
						},
					}, func(ctx context.Context, event *wsevent.Message, msg *echo) error {
						called = true
						return nil
					}),
				}
			})
			cli, cleanup := serve(module, nil)
			defer cleanup()

			send(cli, `{"type":"test.echo","data":{"message":""}}`)
			errorPayload(cli)

			Expect(called).To(BeFalse())
		})

		It("writes the failure in the language negotiated at the handshake", func() {
			// A frame carries no headers, so the handshake is the only place the
			// caller can ever state a preference.
			cli, cleanup := serve(echoChannel(nil), http.Header{"Accept-Language": []string{"ja"}})
			defer cleanup()

			send(cli, `{"type":"test.echo","data":{"message":""}}`)

			Expect(errorPayload(cli).FieldErrors[0].Message).To(Equal("必須です"))
		})
	})

	It("closes the connection when the handler itself fails", func() {
		module := echoChannel(func(c *wskit.Channel) {
			c.Receive = []*wskit.Receiver{
				wskit.Receive[echo]("test.echo", wskit.ReceiveOpts{},
					func(context.Context, *wsevent.Message, *echo) error {
						return errors.New("downstream unavailable")
					}),
			}
		})
		cli, cleanup := serve(module, nil)
		defer cleanup()

		send(cli, `{"type":"test.echo","data":{"message":"hi"}}`)

		// An application failure is not the client's fault to recover from, so
		// it follows the library's rule: a handler error closes the connection.
		Expect(cli.SetReadDeadline(time.Now().Add(testTimeout))).To(Succeed())
		_, _, err := cli.ReadMessage()
		Expect(err).To(HaveOccurred())
	})
})

// asCaller makes every handshake to the channel arrive as caller, the way the
// authentication guard leaves it before the upgrade. nil leaves it anonymous.
func asCaller(caller *authkit.Principal) func(*wsconfig.Module) {
	return func(m *wsconfig.Module) {
		m.Heartbeat.Disable = true
		if caller == nil {
			return
		}
		m.AddHTTPMiddleware(func(r *rest.Request) *rest.Response {
			r.SetContext(authkit.WithPrincipal(r.Context(), caller))
			return nil
		})
	}
}

var _ = Describe("dispatch of a message that declares security", func() {
	jwtCaller := func(scopes ...string) *authkit.Principal {
		return &authkit.Principal{Subject: "usr_1", Scheme: authkit.SchemeJWT, Scopes: scopes}
	}

	var handled bool

	// guarded serves test.echo, open to whoever connected, next to test.write,
	// which needs a caller holding things:write. The channel declares nothing,
	// so these specs are only about the message's own declaration.
	guarded := func(caller *authkit.Principal) (*websocket.Conn, func()) {
		handled = false
		module := echoChannel(func(c *wskit.Channel) {
			c.Receive = append(c.Receive, wskit.Receive[echo]("test.write", wskit.ReceiveOpts{
				Security: &wskit.MessageSecurity{Scopes: []string{"things:write"}},
				BodyRules: []*rule.RuleSet{
					{Field: "message", Rules: []rule.Rule{vkit.Required()}},
				},
			}, func(ctx context.Context, event *wsevent.Message, msg *echo) error {
				handled = true
				return reply.Send(ctx, event.Conn, msg)
			}))
			c.Configure = asCaller(caller)
		})
		return serve(module, nil)
	}

	It("refuses an anonymous caller as unauthenticated, naming the message, and keeps the connection", func() {
		cli, cleanup := guarded(nil)
		defer cleanup()

		send(cli, `{"type":"test.write","data":{"message":"hi"}}`)

		payload := errorPayload(cli)
		Expect(payload.Code).To(Equal(wskit.CodeUnauthenticated))
		Expect(payload.MessageType).To(Equal("test.write"))
		Expect(handled).To(BeFalse())

		// A refused message is the client asking for something it may not
		// have, not a broken client: the rest of the channel stays usable.
		send(cli, `{"type":"test.echo","data":{"message":"still here"}}`)
		Expect(nextEnvelope(cli).Type).To(Equal("test.echo_reply"))
	})

	It("refuses a caller without the scope as forbidden and keeps the connection", func() {
		cli, cleanup := guarded(jwtCaller("things:read"))
		defer cleanup()

		send(cli, `{"type":"test.write","data":{"message":"hi"}}`)

		payload := errorPayload(cli)
		Expect(payload.Code).To(Equal(wskit.CodeForbidden))
		Expect(payload.MessageType).To(Equal("test.write"))
		Expect(handled).To(BeFalse())

		send(cli, `{"type":"test.echo","data":{"message":"still here"}}`)
		Expect(nextEnvelope(cli).Type).To(Equal("test.echo_reply"))
	})

	It("hands the message to a caller with the scope", func() {
		cli, cleanup := guarded(jwtCaller("things:write"))
		defer cleanup()

		send(cli, `{"type":"test.write","data":{"message":"hi"}}`)

		Expect(nextEnvelope(cli).Type).To(Equal("test.echo_reply"))
		Expect(handled).To(BeTrue())
	})

	// A caller holding only admin must meet a message asking for what admin
	// stands for. Judging without the caller's scope policy would refuse such
	// a caller quietly, which is the failure that goes unnoticed.
	It("counts what the caller's scopes imply", func() {
		expander, err := authkit.NewScopeImplications(map[string][]string{"admin": {"things:write"}})
		Expect(err).NotTo(HaveOccurred())
		cli, cleanup := guarded(jwtCaller("admin").WithScopeExpander(expander))
		defer cleanup()

		send(cli, `{"type":"test.write","data":{"message":"hi"}}`)

		Expect(nextEnvelope(cli).Type).To(Equal("test.echo_reply"))
	})

	// A caller who may not send the message must not learn its rules from a
	// validation failure, so the refusal comes first — as it does over HTTP.
	It("judges the caller before the payload is decoded or validated", func() {
		cli, cleanup := guarded(nil)
		defer cleanup()

		send(cli, `{"type":"test.write","data":{"message":""}}`)

		payload := errorPayload(cli)
		Expect(payload.Code).To(Equal(wskit.CodeUnauthenticated))
		Expect(payload.FieldErrors).To(BeEmpty())
	})

	It("leaves the other messages on the channel to the channel's declaration alone", func() {
		cli, cleanup := guarded(nil)
		defer cleanup()

		send(cli, `{"type":"test.echo","data":{"message":"hi"}}`)

		Expect(nextEnvelope(cli).Type).To(Equal("test.echo_reply"))
	})
})

var _ = Describe("NewModule", func() {
	It("lets Configure set up the lifecycle handlers", func() {
		opened := false
		module := echoChannel(func(c *wskit.Channel) {
			c.Configure = func(m *wsconfig.Module) {
				m.Heartbeat.Disable = true
				m.OnOpen = func(context.Context, *wsevent.Open) error {
					opened = true
					return nil
				}
			}
		})
		cli, cleanup := serve(module, nil)
		defer cleanup()

		send(cli, `{"type":"test.echo","data":{"message":"hi"}}`)
		nextEnvelope(cli)

		Expect(opened).To(BeTrue())
	})

	It("does not let Configure take over message handling", func() {
		hijacked := false
		module := echoChannel(func(c *wskit.Channel) {
			c.Configure = func(m *wsconfig.Module) {
				m.Heartbeat.Disable = true
				m.OnMessage = func(context.Context, *wsevent.Message) error {
					hijacked = true
					return nil
				}
			}
		})
		cli, cleanup := serve(module, nil)
		defer cleanup()

		send(cli, `{"type":"test.echo","data":{"message":"hi"}}`)

		// Routing around the catalog is what the declarations exist to prevent,
		// so wskit installs its dispatcher after Configure has run.
		Expect(nextEnvelope(cli).Type).To(Equal("test.echo_reply"))
		Expect(hijacked).To(BeFalse())
	})

	It("lets Configure add OnMessage middlewares, which wrap the dispatcher", func() {
		wrapped := false
		module := echoChannel(func(c *wskit.Channel) {
			c.Configure = func(m *wsconfig.Module) {
				m.Heartbeat.Disable = true
				m.AddOnMessageMiddleware(func(next wsconfig.OnMessageHandler) wsconfig.OnMessageHandler {
					return func(ctx context.Context, event *wsevent.Message) error {
						wrapped = true
						return next(ctx, event)
					}
				})
			}
		})
		cli, cleanup := serve(module, nil)
		defer cleanup()

		send(cli, `{"type":"test.echo","data":{"message":"hi"}}`)

		// Middlewares are not the exception OnMessage is: they still see every
		// frame, and the dispatcher runs as the innermost handler.
		Expect(nextEnvelope(cli).Type).To(Equal("test.echo_reply"))
		Expect(wrapped).To(BeTrue())
	})

	// The receivers run inside the dispatcher, which is the module's OnMessage,
	// so a receiver's error is reported as the handler's own and not as a
	// middleware's.
	It("lets Configure set the other lifecycle handlers, including OnError", func() {
		// OnError runs on the connection's goroutine, so what it saw is handed
		// over rather than written to a variable the spec reads.
		reported := make(chan wserror.ErrorType, 1)
		module := echoChannel(func(c *wskit.Channel) {
			c.Receive = []*wskit.Receiver{
				wskit.Receive[echo]("test.echo", wskit.ReceiveOpts{},
					func(context.Context, *wsevent.Message, *echo) error {
						return errors.New("downstream unavailable")
					}),
			}
			c.Configure = func(m *wsconfig.Module) {
				m.Heartbeat.Disable = true
				m.OnError = func(_ context.Context, event *wsevent.Error) error {
					select {
					case reported <- event.ErrorType:
					default:
					}
					return nil
				}
			}
		})
		cli, cleanup := serve(module, nil)
		defer cleanup()

		send(cli, `{"type":"test.echo","data":{"message":"hi"}}`)
		Expect(cli.SetReadDeadline(time.Now().Add(testTimeout))).To(Succeed())
		_, _, err := cli.ReadMessage()
		Expect(err).To(HaveOccurred())

		Eventually(reported).Should(Receive(Equal(wserror.OnMessage)))
	})

	It("keeps the declared receivers, for the startup checks to read", func() {
		module := echoChannel(nil)

		Expect(module.Receivers()).To(HaveLen(1))
		Expect(module.Receivers()[0].Name()).To(Equal("test.echo"))
	})

	It("keeps the declared path on the runtime module", func() {
		Expect(echoChannel(nil).RuntimeModule().Path).To(Equal(testPath))
	})
})

var _ = Describe("ModuleDoc", func() {
	It("carries the declaration and both message catalogs", func() {
		idempotent := true
		module := echoChannel(func(c *wskit.Channel) {
			c.Summary = "Test channel"
			c.Description = "Longer explanation"
			c.Task = "demo realtime"
			c.AlsoRead = []string{"workflows/realtime.md"}
			c.Related = []string{"Opened after: POST /sessions"}
			c.Behavior = wskit.BehaviorSpec{
				SideEffects: []string{"none"},
				Idempotent:  &idempotent,
				Ordering:    "ordered within one connection",
			}
			c.Security = &wskit.SecuritySpec{Scopes: []string{"users:read"}}
		})

		doc := module.ModuleDoc()

		Expect(doc.Path).To(Equal(testPath))
		Expect(doc.Summary).To(Equal("Test channel"))
		Expect(doc.Task).To(Equal("demo realtime"))
		Expect(doc.AlsoRead).To(Equal([]string{"workflows/realtime.md"}))
		Expect(doc.Related).To(Equal([]string{"Opened after: POST /sessions"}))
		Expect(doc.Security).To(Equal(&wskit.SecuritySpec{Scopes: []string{"users:read"}}))
		Expect(doc.Untyped).To(BeFalse())

		Expect(doc.Receive).To(HaveLen(1))
		Expect(doc.Receive[0].Name).To(Equal("test.echo"))
		Expect(doc.Receive[0].BodyRules).To(HaveLen(1))
		Expect(doc.Send).To(HaveLen(1))
		Expect(doc.Send[0].Name).To(Equal("test.echo_reply"))
	})
})

var _ = Describe("Raw", func() {
	It("marks a hand-built module as untyped rather than dropping it", func() {
		module := wskit.Raw(wsconfig.NewDefaultModule("/ws/legacy"), nil)

		doc := module.ModuleDoc()

		// A reachable channel missing from the document is worse than one the
		// reader can see is undocumented.
		Expect(doc.Path).To(Equal("/ws/legacy"))
		Expect(doc.Untyped).To(BeTrue())
		Expect(doc.Receive).To(BeEmpty())
		Expect(doc.Send).To(BeEmpty())
	})

	It("has no receivers, since its messages are not known", func() {
		Expect(wskit.Raw(wsconfig.NewDefaultModule("/ws/legacy"), nil).Receivers()).To(BeEmpty())
	})

	It("serves the module it was given, untouched", func() {
		raw := wsconfig.NewDefaultModule("/ws/legacy")

		Expect(wskit.Raw(raw, nil).RuntimeModule()).To(BeIdenticalTo(raw))
	})
})

var _ = Describe("a module's security declaration", func() {
	It("is the channel's", func() {
		security := &wskit.SecuritySpec{Public: true}

		module := wskit.NewModule(&wskit.Channel{Path: testPath, Security: security})

		Expect(module.Security()).To(BeIdenticalTo(security))
	})

	// A raw channel is an entry point like any other: the same declaration,
	// the same default.
	It("is the one a raw module was given", func() {
		security := &wskit.SecuritySpec{Scopes: []string{"things:read"}}

		module := wskit.Raw(wsconfig.NewDefaultModule("/ws/legacy"), security)

		Expect(module.Security()).To(BeIdenticalTo(security))
		Expect(module.ModuleDoc().Security).To(BeIdenticalTo(security))
	})

	It("is nil, which requires a caller, when nothing was declared", func() {
		Expect(wskit.NewModule(&wskit.Channel{Path: testPath}).Security().RequiresCaller()).To(BeTrue())
		Expect(wskit.Raw(wsconfig.NewDefaultModule("/ws/legacy"), nil).Security().RequiresCaller()).To(BeTrue())
	})
})
