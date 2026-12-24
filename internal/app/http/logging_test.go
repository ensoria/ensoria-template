package http

import (
	"bytes"
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ensoria/ensoria-template/internal/plamo/restkit"
	"github.com/ensoria/rest/pkg/pipeline"
	"github.com/ensoria/rest/pkg/rest"
)

// controllerFunc is a controller made of one function.
type controllerFunc func(r *rest.Request) *rest.Response

func (f controllerFunc) Handle(r *rest.Request) *rest.Response { return f(r) }

// streaming answers with a streamed body that runs stream.
func streaming(stream func(w *rest.ResponseWriter) error) controllerFunc {
	return func(*rest.Request) *rest.Response {
		return rest.NewStreamingResponse(http.StatusOK, stream)
	}
}

// recordsOfType decodes the captured lines that carry logType.
func recordsOfType(lines [][]byte, logType string) []map[string]any {
	GinkgoHelper()

	var records []map[string]any
	for _, line := range lines {
		if record := decodeRecord(line); record["type"] == logType {
			records = append(records, record)
		}
	}
	return records
}

// serveRequest serves req through p, and passes on the panic net/http would
// take as a request to abandon the response, so that a spec can expect it.
func serveRequest(p *pipeline.HTTP, req *http.Request) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	p.Register(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// A panic reaches the record through the pipeline, which knows nothing about
// declarations or authorization, so whatever the panic value can say about
// itself is all the record can say. Expanding it here is what turns a stack
// trace of generic controller frames into a record naming the endpoint.
var _ = Describe("logPipelineFailure for a panic in the chain", func() {
	drift := &restkit.DeclarationDrift{
		Method: http.MethodPost, Path: "/things", Status: http.StatusAccepted,
	}
	logChainPanic := func(value any) {
		logPipelineFailure(&pipeline.Failure{
			Kind: pipeline.FailureChainPanic, Request: request(), PanicValue: value,
			Stack: []byte("stack"), Outcome: pipeline.OutcomeInternalError,
		})
	}

	It("expands the fields of a contract violation the panic carried", func() {
		lines := captureLogLines(func() { logChainPanic(drift) })

		Expect(lines).To(HaveLen(1))
		Expect(decodeRecord(lines[0])).To(HaveKeyWithValue(panicViolationGroup, map[string]any{
			"method": http.MethodPost,
			"path":   "/things",
			"status": float64(http.StatusAccepted),
		}))
	})

	// An alert on panics matches on the record's type, so the record must carry
	// exactly one. The count is taken on the raw line: the violation must
	// contribute no type at any level, and decoding first would collapse a
	// duplicate key and hide it.
	It("writes one type, and it is the one the caller chose", func() {
		lines := captureLogLines(func() { logChainPanic(drift) })

		Expect(bytes.Count(lines[0], []byte(`"type":`))).To(Equal(1))
		Expect(decodeRecord(lines[0])).To(HaveKeyWithValue("type", "panic_log"))
	})

	// The violation names an endpoint too, and it need not be the one the
	// request was made against — a group keeps the two apart instead of leaving
	// one "method" to overwrite the other.
	It("leaves the record's own fields describing the request", func() {
		lines := captureLogLines(func() { logChainPanic(drift) })

		record := decodeRecord(lines[0])
		Expect(record).To(HaveKeyWithValue("method", http.MethodGet))
		Expect(record[panicViolationGroup]).To(HaveKeyWithValue("method", http.MethodPost))
	})

	It("keeps the record it always wrote for a panic that is not a violation", func() {
		lines := captureLogLines(func() { logChainPanic("boom") })

		record := decodeRecord(lines[0])
		Expect(record).To(HaveKeyWithValue("type", "panic_log"))
		Expect(record).To(HaveKeyWithValue("panic_value", "boom"))
		Expect(record).To(HaveKeyWithValue("stack_trace", "stack"))
		Expect(record).NotTo(HaveKey(panicViolationGroup))
	})
})

var _ = Describe("logPipelineFailure", func() {
	cause := errors.New("the source went away")

	It("writes a panic the pipeline caught as a panic_log that says what the client got", func() {
		lines := captureLogLines(func() {
			logPipelineFailure(&pipeline.Failure{
				Kind: pipeline.FailureChainPanic, Request: request(), PanicValue: "boom",
				Stack: []byte("stack"), Outcome: pipeline.OutcomeTimedOut,
			})
		})

		Expect(lines).To(HaveLen(1))
		Expect(bytes.Count(lines[0], []byte(`"type":`))).To(Equal(1))
		record := decodeRecord(lines[0])
		Expect(record).To(HaveKeyWithValue("type", "panic_log"))
		Expect(record).To(HaveKeyWithValue("level", "ERROR"))
		Expect(record).To(HaveKeyWithValue("outcome", string(pipeline.OutcomeTimedOut)))
		Expect(record).To(HaveKeyWithValue("panic_value", "boom"))
		Expect(record).To(HaveKeyWithValue("stack_trace", "stack"))
		Expect(record).To(HaveKeyWithValue("method", http.MethodGet))
		Expect(record).To(HaveKeyWithValue("path", "/things"))
		Expect(record).To(HaveKey("remote_addr"))
	})

	It("expands the contract violation a panic the pipeline caught carried", func() {
		drift := &restkit.DeclarationDrift{Method: http.MethodPost, Path: "/things", Status: http.StatusAccepted}

		lines := captureLogLines(func() {
			logPipelineFailure(&pipeline.Failure{
				Kind: pipeline.FailureStreamPanic, Request: request(), PanicValue: drift, Outcome: pipeline.OutcomeAborted,
			})
		})

		record := decodeRecord(lines[0])
		Expect(record).To(HaveKeyWithValue("type", "panic_log"))
		Expect(record).To(HaveKey(panicViolationGroup))
	})

	DescribeTable("writes a failure without a panic under a type of its own",
		func(f *pipeline.Failure, logType string) {
			f.Request = request()

			lines := captureLogLines(func() { logPipelineFailure(f) })

			Expect(lines).To(HaveLen(1))
			Expect(bytes.Count(lines[0], []byte(`"type":`))).To(Equal(1))
			record := decodeRecord(lines[0])
			Expect(record).To(HaveKeyWithValue("type", logType))
			Expect(record).To(HaveKeyWithValue("level", "ERROR"))
			Expect(record).To(HaveKeyWithValue("outcome", string(f.Outcome)))
			Expect(record).To(HaveKeyWithValue("method", http.MethodGet))
			Expect(record).To(HaveKeyWithValue("path", "/things"))
			Expect(record).NotTo(HaveKey("panic_value"))
			if f.Err != nil {
				Expect(record).To(HaveKeyWithValue("error", f.Err.Error()))
			} else {
				Expect(record).NotTo(HaveKey("error"))
			}
		},
		Entry("a nil response",
			&pipeline.Failure{Kind: pipeline.FailureNilResponse, Outcome: pipeline.OutcomeInternalError},
			LogTypeNilResponse),
		Entry("a stream that failed with its client still there",
			&pipeline.Failure{Kind: pipeline.FailureStreamError, Err: cause, Outcome: pipeline.OutcomeAborted},
			LogTypeStreamFailed),
		Entry("a body that could not be encoded",
			&pipeline.Failure{Kind: pipeline.FailureEncodeError, Err: cause, Outcome: pipeline.OutcomeInternalError},
			LogTypeResponseEncodeFailed),
		Entry("a response function that returned nothing",
			&pipeline.Failure{Kind: pipeline.FailureResponseFunc, Err: errors.New("HTTP.TimeoutResponse returned no response"), Outcome: pipeline.OutcomeDefaultResponse},
			LogTypeResponseFuncFailed),
	)

	// It is how an event stream ordinarily ends: the browser tab closed.
	It("records nothing for a stream that failed because its client went away", func() {
		lines := captureLogLines(func() {
			logPipelineFailure(&pipeline.Failure{
				Kind: pipeline.FailureStreamError, Request: request(), Err: cause, Outcome: pipeline.OutcomeClientGone,
			})
		})

		Expect(lines).To(BeEmpty())
	})

	// A panic is a defect whoever was listening.
	It("records a stream panic even when its client went away", func() {
		lines := captureLogLines(func() {
			logPipelineFailure(&pipeline.Failure{
				Kind: pipeline.FailureStreamPanic, Request: request(), PanicValue: "boom", Outcome: pipeline.OutcomeClientGone,
			})
		})

		Expect(recordsOfType(lines, "panic_log")).To(ConsistOf(HaveKeyWithValue("outcome", string(pipeline.OutcomeClientGone))))
	})

	It("writes a response function that panicked as a panic_log naming the function", func() {
		lines := captureLogLines(func() {
			logPipelineFailure(&pipeline.Failure{
				Kind: pipeline.FailureResponseFunc, PanicValue: "broken", Stack: []byte("stack"),
				Err: errors.New("HTTP.TimeoutResponse panicked"), Outcome: pipeline.OutcomeDefaultResponse,
			})
		})

		record := decodeRecord(lines[0])
		Expect(record).To(HaveKeyWithValue("type", "panic_log"))
		Expect(record).To(HaveKeyWithValue("error", "HTTP.TimeoutResponse panicked"))
		Expect(record).To(HaveKeyWithValue("outcome", string(pipeline.OutcomeDefaultResponse)))
	})

	// The pipeline does not hand the request over when the timeout answer
	// failed: the handler may still be using it.
	It("leaves the request fields out of a failure that came without its request", func() {
		lines := captureLogLines(func() {
			logPipelineFailure(&pipeline.Failure{
				Kind: pipeline.FailureEncodeError, Err: cause, Outcome: pipeline.OutcomeInternalError,
			})
		})

		record := decodeRecord(lines[0])
		Expect(record).To(HaveKeyWithValue("type", LogTypeResponseEncodeFailed))
		Expect(record).NotTo(HaveKey("method"))
		Expect(record).NotTo(HaveKey("path"))
		Expect(record).NotTo(HaveKey("remote_addr"))
	})

	// A query string can carry a secret, and a failure can be provoked on
	// purpose with a crafted one: the record names the path alone.
	It("identifies the request by its path, leaving the query string out", func() {
		req := rest.NewRequest(httptest.NewRequest(http.MethodGet, "/things?token=s3cret", nil))

		lines := captureLogLines(func() {
			logPipelineFailure(&pipeline.Failure{Kind: pipeline.FailureNilResponse, Request: req, Outcome: pipeline.OutcomeInternalError})
		})

		Expect(decodeRecord(lines[0])).To(HaveKeyWithValue("path", "/things"))
		Expect(string(lines[0])).NotTo(ContainSubstring("s3cret"))
		Expect(decodeRecord(lines[0])).NotTo(HaveKey("url"))
	})

	// A newer rest may report a kind this file has no case for. Dropping it
	// would lose a failure without a trace.
	It("writes a failure of a kind it does not know under a type of its own, naming the kind", func() {
		lines := captureLogLines(func() {
			logPipelineFailure(&pipeline.Failure{Kind: "something_new", Request: request(), Outcome: pipeline.OutcomeInternalError})
		})

		Expect(bytes.Count(lines[0], []byte(`"type":`))).To(Equal(1))
		record := decodeRecord(lines[0])
		Expect(record).To(HaveKeyWithValue("type", LogTypePipelineFailure))
		Expect(record).To(HaveKeyWithValue("kind", "something_new"))
	})
})

// The records as the application writes them: through the pipeline
// newHTTPPipeline builds.
var _ = Describe("logPipelineFailure through the pipeline", func() {
	const trustedOrigins = "https://a.example"

	get := func() *http.Request { return httptest.NewRequest(http.MethodGet, muxHTTPPath, nil) }
	standard := func(ctrl rest.Controller) *pipeline.HTTP {
		return newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Get: ctrl}}, 0, pipelineDeps(trustedOrigins))
	}

	// The panic_log and the access_log of one request say the same outcome:
	// the pipeline, which recovers the panic, is also what knows what the
	// client received. A middleware recovering it would have recorded a 500
	// in every case below.
	It("records a panic in the chain once, as the 500 the client got, in both records", func() {
		var rec *httptest.ResponseRecorder
		lines := captureLogLines(func() { rec = serveRequest(standard(panickingController{}), get()) })

		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
		Expect(recordsOfType(lines, "panic_log")).To(ConsistOf(HaveKeyWithValue("outcome", string(pipeline.OutcomeInternalError))))
		Expect(recordsOfType(lines, "access_log")).To(ConsistOf(SatisfyAll(
			HaveKeyWithValue("status_code", float64(http.StatusInternalServerError)),
			HaveKeyWithValue("outcome", string(pipeline.OutcomeInternalError)),
		)))
	})

	// Before the pipeline recovered it, a panic on the timeout's goroutine
	// with no recovery middleware in the chain was swallowed without a word.
	It("records a panic in the chain, contract violation included, with the timeout on", func() {
		drift := &restkit.DeclarationDrift{Method: http.MethodGet, Path: muxHTTPPath, Status: http.StatusAccepted}
		ctrl := controllerFunc(func(*rest.Request) *rest.Response { panic(drift) })
		p := newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Get: ctrl}}, time.Second, pipelineDeps(trustedOrigins))

		var rec *httptest.ResponseRecorder
		lines := captureLogLines(func() { rec = serveRequest(p, get()) })

		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
		records := recordsOfType(lines, "panic_log")
		Expect(records).To(HaveLen(1))
		Expect(records[0]).To(HaveKeyWithValue("outcome", string(pipeline.OutcomeInternalError)))
		Expect(records[0]).To(HaveKey(panicViolationGroup))
	})

	It("records a panic after the timeout answer was sent as timed_out, in both records", func() {
		release := make(chan struct{})
		reported := make(chan struct{})
		ctrl := controllerFunc(func(*rest.Request) *rest.Response {
			<-release
			panic("late")
		})
		p := newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Get: ctrl}}, 20*time.Millisecond, pipelineDeps(trustedOrigins))
		p.OnFailure = func(f *pipeline.Failure) {
			logPipelineFailure(f)
			close(reported)
		}

		var rec *httptest.ResponseRecorder
		lines := captureLogLines(func() {
			rec = serveRequest(p, get())
			close(release)
			Eventually(reported).Should(BeClosed())
		})

		Expect(rec.Code).To(Equal(http.StatusServiceUnavailable))
		Expect(recordsOfType(lines, "panic_log")).To(ConsistOf(HaveKeyWithValue("outcome", string(pipeline.OutcomeTimedOut))))
		Expect(recordsOfType(lines, "access_log")).To(ConsistOf(HaveKeyWithValue("outcome", string(pipeline.OutcomeTimedOut))))
	})

	// A failure keeps the outcome OnFailure was told, whatever the client did,
	// so the access log says internal_error too. A recovery middleware's 500
	// was an ordinary response, which the access log called client_gone while
	// the panic_log called it internal_error.
	It("records a panic after the client went away the same way in both records", func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		lines := captureLogLines(func() { serveRequest(standard(panickingController{}), get().WithContext(ctx)) })

		Expect(recordsOfType(lines, "panic_log")).To(ConsistOf(HaveKeyWithValue("outcome", string(pipeline.OutcomeInternalError))))
		Expect(recordsOfType(lines, "access_log")).To(ConsistOf(HaveKeyWithValue("outcome", string(pipeline.OutcomeInternalError))))
	})

	// A streamed body is written after the chain has returned; the pipeline
	// catches its panic while writing it.
	It("records a stream panic before the first byte as a panic_log, answered with the 500", func() {
		ctrl := streaming(func(*rest.ResponseWriter) error { panic("mid-stream") })

		var rec *httptest.ResponseRecorder
		lines := captureLogLines(func() { rec = serveRequest(standard(ctrl), get()) })

		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
		Expect(recordsOfType(lines, "panic_log")).To(ConsistOf(SatisfyAll(
			HaveKeyWithValue("panic_value", "mid-stream"),
			HaveKeyWithValue("outcome", string(pipeline.OutcomeInternalError)),
		)))
	})

	// The access_log says 200 for this request, the status the client got
	// before the connection was cut; its outcome and the panic_log are what
	// say the stream did not complete.
	It("records a stream panic after the first byte as a panic_log, its connection cut", func() {
		ctrl := streaming(func(w *rest.ResponseWriter) error {
			_, _ = w.Write([]byte("data: 1\n\n"))
			w.Flush()
			panic("mid-stream")
		})

		lines := captureLogLines(func() {
			Expect(func() { serveRequest(standard(ctrl), get()) }).To(PanicWith(http.ErrAbortHandler))
		})

		Expect(recordsOfType(lines, "access_log")).To(ConsistOf(SatisfyAll(
			HaveKeyWithValue("status_code", float64(http.StatusOK)),
			HaveKeyWithValue("outcome", string(pipeline.OutcomeAborted)),
		)))
		Expect(recordsOfType(lines, "panic_log")).To(ConsistOf(HaveKeyWithValue("outcome", string(pipeline.OutcomeAborted))))
	})

	It("records a stream that returned an error as stream_failed_log", func() {
		ctrl := streaming(func(*rest.ResponseWriter) error { return errors.New("the source went away") })

		var rec *httptest.ResponseRecorder
		lines := captureLogLines(func() { rec = serveRequest(standard(ctrl), get()) })

		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
		Expect(recordsOfType(lines, LogTypeStreamFailed)).To(ConsistOf(SatisfyAll(
			HaveKeyWithValue("error", "the source went away"),
			HaveKeyWithValue("outcome", string(pipeline.OutcomeInternalError)),
		)))
	})

	It("records nothing for a stream whose client went away", func() {
		ctrl := streaming(func(*rest.ResponseWriter) error { return context.Canceled })
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		lines := captureLogLines(func() {
			Expect(func() { serveRequest(standard(ctrl), get().WithContext(ctx)) }).To(PanicWith(http.ErrAbortHandler))
		})

		Expect(recordsOfType(lines, LogTypeStreamFailed)).To(BeEmpty())
		Expect(recordsOfType(lines, "panic_log")).To(BeEmpty())
	})

	It("records a handler that answered nil as nil_response_log", func() {
		var rec *httptest.ResponseRecorder
		lines := captureLogLines(func() { rec = serveRequest(standard(nilController{}), get()) })

		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
		Expect(recordsOfType(lines, LogTypeNilResponse)).To(ConsistOf(SatisfyAll(
			HaveKeyWithValue("method", http.MethodGet),
			HaveKeyWithValue("outcome", string(pipeline.OutcomeInternalError)),
		)))
	})

	It("records a body that could not be encoded as response_encode_failed_log", func() {
		ctrl := controllerFunc(func(*rest.Request) *rest.Response {
			return &rest.Response{Code: http.StatusOK, Body: map[string]float64{"x": math.NaN()}}
		})

		var rec *httptest.ResponseRecorder
		lines := captureLogLines(func() { rec = serveRequest(standard(ctrl), get()) })

		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
		Expect(recordsOfType(lines, LogTypeResponseEncodeFailed)).To(ConsistOf(HaveKey("error")))
	})
})

var _ = Describe("logServed", func() {
	served := func() *pipeline.Served {
		req := httptest.NewRequest(http.MethodGet, "/things?token=s3cret", nil)
		req.Header.Set("User-Agent", "probe/1.0")
		return &pipeline.Served{
			Request:  req,
			Status:   http.StatusOK,
			Bytes:    42,
			Duration: 1500 * time.Millisecond,
			Outcome:  pipeline.OutcomeCompleted,
		}
	}

	It("writes one INFO access_log with what the client was sent", func() {
		lines := captureLogLines(func() { logServed(served()) })

		Expect(lines).To(HaveLen(1))
		Expect(bytes.Count(lines[0], []byte(`"type":`))).To(Equal(1))
		record := decodeRecord(lines[0])
		Expect(record).To(HaveKeyWithValue("type", "access_log"))
		Expect(record).To(HaveKeyWithValue("level", "INFO"))
		Expect(record).To(HaveKeyWithValue("method", http.MethodGet))
		Expect(record).To(HaveKeyWithValue("status_code", float64(http.StatusOK)))
		Expect(record).To(HaveKeyWithValue("outcome", string(pipeline.OutcomeCompleted)))
		Expect(record).To(HaveKeyWithValue("duration_ms", float64(1500)))
		Expect(record).To(HaveKeyWithValue("bytes", float64(42)))
		Expect(record).To(HaveKey("remote_addr"))
		Expect(record).To(HaveKeyWithValue("user_agent", "probe/1.0"))
	})

	It("identifies the request by its path, leaving the query string out", func() {
		lines := captureLogLines(func() { logServed(served()) })

		Expect(decodeRecord(lines[0])).To(HaveKeyWithValue("path", "/things"))
		Expect(string(lines[0])).NotTo(ContainSubstring("s3cret"))
	})

	// A failure has an ERROR record of its own; this one stays INFO so that
	// one failure does not fire two alerts.
	It("stays INFO for a request that failed", func() {
		s := served()
		s.Status = http.StatusInternalServerError
		s.Outcome = pipeline.OutcomeInternalError

		lines := captureLogLines(func() { logServed(s) })

		Expect(decodeRecord(lines[0])).To(HaveKeyWithValue("level", "INFO"))
	})
})

// The access_log as the application writes it: through the pipeline
// newHTTPPipeline builds. Before it was written from OnServed, a middleware
// wrote it from the response the chain returned, and every row below but the
// first said 200.
var _ = Describe("the access log through the pipeline", func() {
	const trustedOrigins = "https://a.example"

	get := func() *http.Request { return httptest.NewRequest(http.MethodGet, muxHTTPPath, nil) }
	standard := func(ctrl rest.Controller) *pipeline.HTTP {
		return newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Get: ctrl}}, 0, pipelineDeps(trustedOrigins))
	}
	accessLogOf := func(lines [][]byte) map[string]any {
		GinkgoHelper()
		records := recordsOfType(lines, "access_log")
		Expect(records).To(HaveLen(1))
		return records[0]
	}

	It("records a response that completed, with its status, size and duration", func() {
		var rec *httptest.ResponseRecorder
		lines := captureLogLines(func() {
			rec = serveRequest(standard(controllerFunc(func(*rest.Request) *rest.Response {
				return &rest.Response{Code: http.StatusOK, Body: map[string]int{"id": 1}}
			})), get())
		})

		record := accessLogOf(lines)
		Expect(record).To(HaveKeyWithValue("status_code", float64(http.StatusOK)))
		Expect(record).To(HaveKeyWithValue("outcome", string(pipeline.OutcomeCompleted)))
		Expect(record).To(HaveKeyWithValue("bytes", float64(rec.Body.Len())))
		Expect(record).To(HaveKey("duration_ms"))
		Expect(record).To(HaveKeyWithValue("path", muxHTTPPath))
	})

	DescribeTable("records the status the client got, not the one the handler returned",
		func(ctrl rest.Controller, status int, outcome pipeline.Outcome) {
			lines := captureLogLines(func() { serveRequest(standard(ctrl), get()) })

			record := accessLogOf(lines)
			Expect(record).To(HaveKeyWithValue("status_code", float64(status)))
			Expect(record).To(HaveKeyWithValue("outcome", string(outcome)))
		},
		Entry("a body that could not be encoded",
			controllerFunc(func(*rest.Request) *rest.Response {
				return &rest.Response{Code: http.StatusOK, Body: map[string]float64{"x": math.NaN()}}
			}),
			http.StatusInternalServerError, pipeline.OutcomeInternalError),
		Entry("a handler that answered nil", nilController{}, http.StatusInternalServerError, pipeline.OutcomeInternalError),
		Entry("a panic in the chain", panickingController{}, http.StatusInternalServerError, pipeline.OutcomeInternalError),
		Entry("a stream that failed before its first byte",
			streaming(func(*rest.ResponseWriter) error { return errors.New("the source went away") }),
			http.StatusInternalServerError, pipeline.OutcomeInternalError),
	)

	It("records a request the handler timeout answered as the 503 it got", func() {
		blocked := &blockedController{release: make(chan struct{})}
		DeferCleanup(func() { close(blocked.release) })
		p := newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Get: blocked}}, 20*time.Millisecond, pipelineDeps(trustedOrigins))

		lines := captureLogLines(func() { serveRequest(p, get()) })

		record := accessLogOf(lines)
		Expect(record).To(HaveKeyWithValue("status_code", float64(http.StatusServiceUnavailable)))
		Expect(record).To(HaveKeyWithValue("outcome", string(pipeline.OutcomeTimedOut)))
	})

	It("records a stream whose client went away as client_gone", func() {
		ctrl := streaming(func(*rest.ResponseWriter) error { return context.Canceled })
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		lines := captureLogLines(func() {
			Expect(func() { serveRequest(standard(ctrl), get().WithContext(ctx)) }).To(PanicWith(http.ErrAbortHandler))
		})

		Expect(accessLogOf(lines)).To(HaveKeyWithValue("outcome", string(pipeline.OutcomeClientGone)))
	})

	It("records a HEAD request with no body bytes", func() {
		ctrl := controllerFunc(func(*rest.Request) *rest.Response {
			return &rest.Response{Code: http.StatusOK, Body: map[string]int{"id": 1}}
		})

		lines := captureLogLines(func() {
			serveRequest(standard(ctrl), httptest.NewRequest(http.MethodHead, muxHTTPPath, nil))
		})

		record := accessLogOf(lines)
		Expect(record).To(HaveKeyWithValue("method", http.MethodHead))
		Expect(record).To(HaveKeyWithValue("status_code", float64(http.StatusOK)))
		Expect(record).To(HaveKeyWithValue("bytes", float64(0)))
	})
})
