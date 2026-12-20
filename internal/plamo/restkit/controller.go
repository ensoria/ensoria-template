package restkit

import (
	"net/http"
	"reflect"

	"github.com/ensoria/ensoria-template/internal/plamo/vkit"
	"github.com/ensoria/rest/pkg/rest"
	"github.com/ensoria/validator/pkg/rule"
	"github.com/ensoria/validator/pkg/verr"
)

const (
	// validationErrorStatus は入力検証に失敗したときのステータス(docai 準拠: 422)。
	validationErrorStatus = http.StatusUnprocessableEntity
	// validationFailedCode / validationFailedMessage は検証エラーエンベロープの既定コード/文言。
	validationFailedCode    = "validation_failed"
	validationFailedMessage = "input is invalid"
	// parseErrorCode は verr.ParseError が用いるリクエスト全体エラーのコード。
	parseErrorCode = "not_parsable"
	// internalErrorMessage はハンドラが型不明のエラーを返したときの公開メッセージ。
	internalErrorMessage = "internal server error"
)

// InternalErrorCode is the machine-readable code for a failure that is this
// application's own: an error a handler did not classify, a contract an
// endpoint broke, or a WebSocket handshake this side could not complete.
const InternalErrorCode = "internal_error"

// HTTPError はハンドラが返すエラーのうち、ステータス/コードを自ら決められるもの。
// これを実装したエラーは、そのステータス・コードでクライアントに返される。
// 実装しないエラーは 500 internal_error に丸められる(内部詳細を漏らさない)。
type HTTPError interface {
	error
	Status() int
	Code() string
}

// ErrorEnvelope は docai のエラー本文形 `{"error": {...}}` に対応する。
type ErrorEnvelope struct {
	Error ErrorDetail `json:"error"`
}

// ErrorDetail はエラーのコード・表示メッセージと、任意のフィールド単位エラー。
type ErrorDetail struct {
	Code        string             `json:"code"`
	Message     string             `json:"message"`
	FieldErrors []FieldErrorDetail `json:"field_errors,omitempty"`
}

// FieldErrorDetail は docai の field_errors の1要素(表示言語1つに絞ったもの)。
type FieldErrorDetail struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// NewController は Endpoint を rest.Controller に適合させたコントローラを返す。
// rest.Module の Get/Post/... にそのまま代入できる。
func NewController[Req any, Res any](ep *Endpoint[Req, Res]) rest.Controller {
	return &endpointController[Req, Res]{ep: ep}
}

// endpointController は Endpoint をラップして rest.Controller と Documented を満たす。
type endpointController[Req any, Res any] struct {
	ep *Endpoint[Req, Res]
}

// The pipeline asks every controller which request bodies it accepts.
var _ rest.BodyTypes = (*endpointController[NoBody, NoBody])(nil)

// AcceptedBodyTypes tells the pipeline that the endpoint accepts a JSON body
// only. A body of any other media type is refused with a 415 before the
// endpoint runs, which keeps what the pipeline accepts in step with what Handle
// can read: the body is decoded by vkit.RestRequestBody, which reads JSON
// whatever the Content-Type says, so an XML body would otherwise get as far as
// a puzzling 400 not_parsable.
//
// A fresh slice is returned each time, so that a caller that changes it cannot
// change what every other request is checked against.
func (c *endpointController[Req, Res]) AcceptedBodyTypes() []string {
	return []string{rest.MediaTypeJSON}
}

// The pipeline asks every controller whether it takes the request before it
// looks at the body.
var _ rest.Admitter = (*endpointController[NoBody, NoBody])(nil)

// Admit refuses a caller the endpoint's Security does not admit, with the 401
// or 403 Handle would give. The pipeline asks before it checks the body, so a
// caller the endpoint would refuse is told so, rather than told by a 415 which
// media types the endpoint reads.
func (c *endpointController[Req, Res]) Admit(r *rest.Request) *rest.Response {
	return authorize(c.ep.Security, r)
}

// Handle は検証 → ハンドラ呼び出し → Result 変換の順で処理する。
func (c *endpointController[Req, Res]) Handle(r *rest.Request) *rest.Response {
	langs := preferredLangs(r)

	// 0. 呼び出し元の確認。検証より先に行う —— 認証されていない相手に
	//    どんなフィールドがありどう制約されているかを教えないため。
	//
	// Through the pipeline, Admit has asked the same before the body check.
	// It is asked again here so that Handle called directly is no less
	// strict; the answer is the same, since nothing between the two changes
	// who the caller is.
	if res := authorize(c.ep.Security, r); res != nil {
		return res
	}

	// 1. リクエストボディの解析 + 検証
	req, vErrs := vkit.RestRequestBody[Req](r, c.ep.BodyRules...)
	if vErrs.HasErrors() {
		return validationErrorResponse(vErrs, langs)
	}

	// 2. パス/クエリパラメータの検証
	if vErrs := validatePathParams(r, c.ep.PathRules); vErrs.HasErrors() {
		return validationErrorResponse(vErrs, langs)
	}
	if vErrs := validateQueryParams(r, c.ep.QueryRules); vErrs.HasErrors() {
		return validationErrorResponse(vErrs, langs)
	}

	// 3. ハンドラ実行
	//
	// The state is placed before the handler runs, so that Authorize has
	// somewhere to record that it ran and this method can tell afterwards
	// whether it did. It is a pointer, so a handler deriving a context of its
	// own still writes to the value read below.
	state := &authorizationState{check: resourceCheckOf(c.ep.Security)}
	r.SetContext(withAuthorizationState(r.Context(), state))

	result, err := c.ep.Handle(r, req)
	if err != nil {
		return errorResponse(err)
	}

	// 3.5. 宣言したリソース判定が実際に走ったかを確かめる。
	//
	// 成功応答のときだけ検査する —— ハンドラがエラーを返したなら、そもそも
	// リソースは提供されていないので、判定が走っていないのは正しい。
	if res := state.verify(r); res != nil {
		return res
	}

	// 4. 成功レスポンス(Produces が指定されていれば形式を固定)
	res := result.ToResponse(c.ep.Success)
	// 宣言していないステータスを返していないか確かめる(生成ドキュメントとの乖離を防ぐ)。
	checkDeclaredStatus(r, res.Code, c.ep.Success, c.ep.Responses)
	if res.ContentType == "" && c.ep.Produces != "" {
		res.ContentType = c.ep.Produces
	}
	return res
}

// EndpointDoc は apidoc 向けに、型情報と宣言メタを非ジェネリックな形で公開する。
func (c *endpointController[Req, Res]) EndpointDoc() EndpointDoc {
	return EndpointDoc{
		Summary:           c.ep.Summary,
		Description:       c.ep.Description,
		FieldDocs:         c.ep.FieldDocs,
		RequestFieldDocs:  c.ep.RequestFieldDocs,
		ResponseFieldDocs: c.ep.ResponseFieldDocs,
		IDPrefix:          c.ep.IDPrefix,
		Task:              c.ep.Task,
		AlsoRead:          c.ep.AlsoRead,
		Related:           c.ep.Related,
		ReqType:           reflect.TypeFor[Req](),
		ResType:           reflect.TypeFor[Res](),
		BodyRules:         c.ep.BodyRules,
		PathRules:         c.ep.PathRules,
		QueryRules:        c.ep.QueryRules,
		Success:           c.ep.Success,
		ResponseHeaders:   c.ep.ResponseHeaders,
		Produces:          c.ep.Produces,
		Responses:         c.ep.Responses,
		Errors:            c.ep.Errors,
		Security:          c.ep.Security,
		Behavior:          c.ep.Behavior,
	}
}

// validatePathParams は PathRules の各フィールドを r.PathValue から取り出して検証する。
func validatePathParams(r *rest.Request, rules []*rule.RuleSet) verr.ValidationErrors {
	if len(rules) == 0 {
		return nil
	}
	values := make(map[string]any, len(rules))
	for _, rs := range rules {
		v, _ := r.PathValue(rs.Field)
		values[rs.Field] = v
	}
	return vkit.Map(values, rules...)
}

// validateQueryParams は QueryRules の各フィールドを r.Query から取り出して検証する。
func validateQueryParams(r *rest.Request, rules []*rule.RuleSet) verr.ValidationErrors {
	if len(rules) == 0 {
		return nil
	}
	values := make(map[string]any, len(rules))
	for _, rs := range rules {
		v, _ := r.Query(rs.Field)
		values[rs.Field] = v
	}
	return vkit.Map(values, rules...)
}

// validationErrorResponse は中立形 verr.ValidationErrors を docai のエラーエンベロープに整形する。
// 表示言語は langs(優先順)から利用可能なものを選ぶ(多言語は verr 側が保持しているので情報は失われない)。
// Field が空のリクエスト全体エラー(パース失敗)は field_errors ではなく top-level に載せる。
func validationErrorResponse(vErrs verr.ValidationErrors, langs []string) *rest.Response {
	detail := ErrorDetail{Code: validationFailedCode, Message: validationFailedMessage}
	status := validationErrorStatus

	for _, fe := range vErrs {
		msg := vkit.PickMessage(fe.Messages, langs)
		if fe.Field == "" {
			// リクエスト全体エラー(例: JSON パース失敗)は top-level メッセージにする
			detail.Code = fe.Code
			detail.Message = msg
			if fe.Code == parseErrorCode {
				status = http.StatusBadRequest
			}
			continue
		}
		detail.FieldErrors = append(detail.FieldErrors, FieldErrorDetail{
			Field:   fe.Field,
			Code:    fe.Code,
			Message: msg,
		})
	}

	return &rest.Response{
		Code: status,
		Body: &ErrorEnvelope{Error: detail},
	}
}

// preferredLangs は Accept-Language を解析し、表示言語の優先順リストを返す。
// 解析そのものは vkit が持つ —— WebSocket 側も同じ選択を行うため、
// 二重に実装すると同じ呼び出し元が経路によって別の言語を受け取り得る。
func preferredLangs(r *rest.Request) []string {
	header, _ := r.Header("Accept-Language")
	return vkit.PreferredLangs(header)
}

// errorResponse はハンドラが返したエラーをレスポンスに変換する。
// HTTPError を実装していればそのステータス/コード、そうでなければ 500 に丸める。
func errorResponse(err error) *rest.Response {
	if he, ok := err.(HTTPError); ok {
		return &rest.Response{
			Code: he.Status(),
			Body: &ErrorEnvelope{Error: ErrorDetail{Code: he.Code(), Message: he.Error()}},
		}
	}
	return InternalErrorResponse()
}

// InternalErrorResponse is the answer given when the failure is this
// application's own: an error the handler did not classify, a contract the
// endpoint broke, or a WebSocket handshake this side could not complete. The
// caller is told nothing beyond that, deliberately — what went wrong inside is
// not theirs to see, and the record written alongside is where it is said.
//
// It is exported so that every 500 this application answers reads the same,
// whichever part of it gave up. Each call builds a new response, so the
// function itself is what the pipeline and the recovery middleware are given.
func InternalErrorResponse() *rest.Response {
	return &rest.Response{
		Code: http.StatusInternalServerError,
		Body: &ErrorEnvelope{Error: ErrorDetail{Code: InternalErrorCode, Message: internalErrorMessage}},
	}
}
