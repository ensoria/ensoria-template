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

// A panic reaches this function through middleware that knows nothing about
// declarations or authorization, so whatever the panic value can say about
// itself is all the record can say. Expanding it here is what turns a stack
// trace of generic controller frames into a record naming the endpoint.
var _ = Describe("logPanicDetails", func() {
	drift := &restkit.DeclarationDrift{
		Method: http.MethodPost, Path: "/things", Status: http.StatusAccepted,
	}

	It("expands the fields of a contract violation the panic carried", func() {
		lines := captureLogLines(func() { logPanicDetails(request(), drift, []byte("stack")) })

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
		lines := captureLogLines(func() { logPanicDetails(request(), drift, []byte("stack")) })

		Expect(bytes.Count(lines[0], []byte(`"type":`))).To(Equal(1))
		Expect(decodeRecord(lines[0])).To(HaveKeyWithValue("type", "panic_log"))
	})

	// The violation names an endpoint too, and it need not be the one the
	// request was made against — a group keeps the two apart instead of leaving
	// one "method" to overwrite the other.
	It("leaves the record's own fields describing the request", func() {
		lines := captureLogLines(func() { logPanicDetails(request(), drift, []byte("stack")) })

		record := decodeRecord(lines[0])
		Expect(record).To(HaveKeyWithValue("method", http.MethodGet))
		Expect(record[panicViolationGroup]).To(HaveKeyWithValue("method", http.MethodPost))
	})

	// The pipeline's own panic records say what the client got, and a search
	// for it must not depend on which of the two caught the panic.
	It("says the client was answered with the 500", func() {
		lines := captureLogLines(func() { logPanicDetails(request(), "boom", []byte("stack")) })

		Expect(decodeRecord(lines[0])).To(HaveKeyWithValue("outcome", string(pipeline.OutcomeInternalError)))
	})

	It("keeps the record it always wrote for a panic that is not a violation", func() {
		lines := captureLogLines(func() { logPanicDetails(request(), "boom", []byte("stack")) })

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
		Expect(record).To(HaveKeyWithValue("url", "/things"))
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
			Expect(record).To(HaveKeyWithValue("url", "/things"))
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
		Expect(record).NotTo(HaveKey("url"))
		Expect(record).NotTo(HaveKey("remote_addr"))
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

// The records as the application writes them: through the pipeline, with the
// chain newHTTPPipeline builds unless a spec needs it without the recovery
// middleware.
var _ = Describe("logPipelineFailure through the pipeline", func() {
	const trustedOrigins = "https://a.example"

	get := func() *http.Request { return httptest.NewRequest(http.MethodGet, muxHTTPPath, nil) }
	standard := func(ctrl rest.Controller) *pipeline.HTTP {
		return newHTTPPipeline([]*rest.Module{{Path: muxHTTPPath, Get: ctrl}}, 0, pipelineDeps(trustedOrigins))
	}

	// Before the pipeline recovered it, a panic on the timeout's goroutine
	// with no recovery middleware in the chain was swallowed without a word.
	It("records a panic no recovery middleware caught, contract violation included, with the timeout on", func() {
		drift := &restkit.DeclarationDrift{Method: http.MethodGet, Path: muxHTTPPath, Status: http.StatusAccepted}
		p := &pipeline.HTTP{
			Timeout:   time.Second,
			OnFailure: logPipelineFailure,
			Modules:   []*rest.Module{{Path: muxHTTPPath, Get: controllerFunc(func(*rest.Request) *rest.Response { panic(drift) })}},
		}

		var rec *httptest.ResponseRecorder
		lines := captureLogLines(func() { rec = serveRequest(p, get()) })

		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
		records := recordsOfType(lines, "panic_log")
		Expect(records).To(HaveLen(1))
		Expect(records[0]).To(HaveKeyWithValue("outcome", string(pipeline.OutcomeInternalError)))
		Expect(records[0]).To(HaveKey(panicViolationGroup))
	})

	It("records a panic after the timeout answer was sent as timed_out", func() {
		release := make(chan struct{})
		reported := make(chan struct{})
		p := &pipeline.HTTP{
			Timeout: 20 * time.Millisecond,
			OnFailure: func(f *pipeline.Failure) {
				logPipelineFailure(f)
				close(reported)
			},
			Modules: []*rest.Module{{Path: muxHTTPPath, Get: controllerFunc(func(*rest.Request) *rest.Response {
				<-release
				panic("late")
			})}},
		}

		var rec *httptest.ResponseRecorder
		lines := captureLogLines(func() {
			rec = serveRequest(p, get())
			close(release)
			Eventually(reported).Should(BeClosed())
		})

		Expect(rec.Code).To(Equal(http.StatusServiceUnavailable))
		Expect(recordsOfType(lines, "panic_log")).To(ConsistOf(HaveKeyWithValue("outcome", string(pipeline.OutcomeTimedOut))))
	})

	It("records a panic the recovery middleware caught once, as the 500 it answered", func() {
		var rec *httptest.ResponseRecorder
		lines := captureLogLines(func() { rec = serveRequest(standard(panickingController{}), get()) })

		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
		Expect(recordsOfType(lines, "panic_log")).To(ConsistOf(HaveKeyWithValue("outcome", string(pipeline.OutcomeInternalError))))
	})

	// A streamed body is written after the chain has returned, so the
	// recovery middleware is no longer around to catch its panic.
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

	// The access_log says 200 for this request: it is written when the chain
	// returns, before the stream runs. The panic_log is what says otherwise.
	It("records a stream panic after the first byte as a panic_log, its connection cut", func() {
		ctrl := streaming(func(w *rest.ResponseWriter) error {
			_, _ = w.Write([]byte("data: 1\n\n"))
			w.Flush()
			panic("mid-stream")
		})

		lines := captureLogLines(func() {
			Expect(func() { serveRequest(standard(ctrl), get()) }).To(PanicWith(http.ErrAbortHandler))
		})

		Expect(recordsOfType(lines, "access_log")).To(ConsistOf(HaveKeyWithValue("status_code", float64(http.StatusOK))))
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
