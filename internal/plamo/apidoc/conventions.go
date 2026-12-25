package apidoc

import "github.com/ensoria/encli/pkg/apicontract"

import "reflect"

// Conventions は API 全体の共通規約(docai CONVENTIONS.md の素材)。
// 実行時 config / pipeline 由来の値(BaseURLs/CORS/GlobalMiddlewares/AuthMethod)は
// describe 実行時に populate する。CommonError は型から組める。
type Conventions struct {
	BaseURLs map[string]string `json:"base_urls,omitempty"` // 環境名 → ベース URL
	// SecuritySchemes は呼び出し元が資格情報を提示できる方式。設定から組み立てる。
	SecuritySchemes []SecurityScheme `json:"security_schemes,omitempty"`
	// ScopeImplications maps a scope to the scopes it stands for.
	//
	// Without it a generated document is misleading rather than merely
	// incomplete: an endpoint declaring `orders:write` says nothing about admin,
	// so a reader holding admin would conclude they cannot call it. The
	// declaration is right to stay silent — which scope implies which is the
	// application's policy, not the endpoint's — so the policy is published
	// once, here.
	ScopeImplications map[string][]string `json:"scope_implications,omitempty"`
	// AuthMethod は上記で表せない補足を書く自由記述欄(任意)。
	AuthMethod        string   `json:"auth_method,omitempty"`
	CORS              *CORS    `json:"cors,omitempty"`
	CommonError       *Schema  `json:"common_error,omitempty"` // 全エンドポイント共通のエラー本文形
	GlobalMiddlewares []string `json:"global_middlewares,omitempty"`
	// FrameworkResponses are the answers the application gives on its own
	// behalf rather than an endpoint's: the refusals of the global middlewares
	// and the answers of the HTTP pipeline itself. Their body is CommonError.
	//
	// A client's shared error handling has to expect them from endpoints that
	// declare none of them, which is why they are published once, here.
	FrameworkResponses []*FrameworkResponse `json:"framework_responses,omitempty"`
	// HeadServedAsGet reports that every endpoint answering GET answers HEAD
	// too, with the same status and headers and no body. Those HEAD operations
	// are not listed as endpoints of their own.
	HeadServedAsGet bool `json:"head_served_as_get,omitempty"`
}

// FrameworkResponse is one answer the application gives on its own behalf: a
// global middleware refusing a request, or the HTTP pipeline answering a
// request no endpoint took or none finished. Its body is the common error
// shape, with Code in it.
//
// Unmatched, Methods, WithBody and Secured say which requests it can answer.
// All of them unset means every request an endpoint takes.
//
// The same status and code can appear more than once, when the application
// gives them for different reasons to different requests.
type FrameworkResponse struct {
	Status int    `json:"status"`
	Code   string `json:"code"`
	// Condition says what makes the application answer so.
	Condition string `json:"condition"`
	// CallerAction says what a caller should do about it.
	CallerAction string `json:"caller_action,omitempty"`
	// Headers are the response headers a caller acts on, such as the Allow
	// header of a 405.
	Headers []ResponseHeader `json:"headers,omitempty"`
	// Unmatched marks an answer to a request no endpoint takes: one to a path
	// no endpoint is at, or with a method none of the endpoints at its path
	// answers. It belongs to no endpoint.
	Unmatched bool `json:"unmatched,omitempty"`
	// Methods limits it to requests with these methods. Empty means any.
	Methods []string `json:"methods,omitempty"`
	// WithBody limits it to requests that carry a body.
	WithBody bool `json:"with_body,omitempty"`
	// Secured limits it to endpoints that need a verified caller: those whose
	// security is not public.
	Secured bool `json:"secured,omitempty"`
}

// SecurityScheme は資格情報の提示方式1つ。
// Name は Endpoint.Security.Schemes が参照する識別子(authkit.SchemeJWT など)で、
// OpenAPI の components.securitySchemes のキーにもそのまま使う。
type SecurityScheme struct {
	Name string `json:"name"`
	// Type は "http"(Authorization ヘッダ)か "apiKey"(任意のヘッダ)。
	Type string `json:"type"`
	// Scheme は Type=="http" のときの認証スキーム(例 "bearer")。
	Scheme string `json:"scheme,omitempty"`
	// BearerFormat は bearer トークンの形式(例 "JWT")。
	BearerFormat string `json:"bearer_format,omitempty"`
	// In は Type=="apiKey" の資格情報が乗る場所("header" / "cookie" / "query")。
	In string `json:"in,omitempty"`
	// ParameterName はその乗り物の名前 —— In に応じてヘッダ名・Cookie 名・
	// クエリパラメータ名を指す。
	//
	// Cookie のスキームができるまでは HeaderName という名前だったが、それでは
	// 値の半分について嘘になる(セッション ID を「ヘッダに入れろ」と読める文書が
	// 生成される)。出力先の2形式はどちらもこの値を `name` と呼び、何の名前かは
	// `in` に決めさせているので、中立な名前がそのまま忠実な写しにもなる。
	ParameterName string `json:"parameter_name,omitempty"`
	// Description は呼び出し元向けの補足。
	Description string `json:"description,omitempty"`
}

// SecurityScheme の Type / In / Scheme に使う値(OpenAPI の語彙に合わせる)。
//
// 値そのものは [apicontract] が持つ。ここはその再輸出であり、
// **読み取り側(encli のレンダラ)と同じ定数を指している**。
// この JSON を書く側と読む側は別モジュールで互いのソースを見られないので、
// レンダラが分岐に使う文字列を両側で綴ると、食い違ったときに誰も気づけない
// —— フィールドは届いているので、既定値に落ちた文書が黙って出るだけになる。
// 詳しい理由は apicontract のパッケージコメントを参照。
const (
	SecuritySchemeTypeHTTP   = apicontract.SchemeTypeHTTP
	SecuritySchemeTypeAPIKey = apicontract.SchemeTypeAPIKey
	SecuritySchemeInHeader   = apicontract.InHeader
	SecuritySchemeInCookie   = apicontract.InCookie
	SecuritySchemeInQuery    = apicontract.InQuery
	SecuritySchemeBearer     = apicontract.SchemeBearer
	BearerFormatJWT          = apicontract.BearerFormatJWT
)

// GlobalMiddlewares に載せる名前。
//
// この一覧のうち **MiddlewareCSRF だけが生成側との契約**である。Cookie で
// 資格情報を運ぶ API の生成ドキュメントは、このミドルウェアが実際に名前を
// 連ねているときだけ「サーバがクロスサイトの状態変更を拒否する」と書く。
// 外したアプリが、持っていない保護を約束されないようにするための照合であり、
// 綴りが食い違うと**保護は生きたままドキュメントからだけ消える**
// —— しかも、読み手には安心して見える方向に。
//
// 残りはこのアプリケーションが自分で決める名前で、生成側は素通しするだけ。
// プロジェクトが独自のミドルウェアを足すなら、ここに好きな名前を足してよい
// —— 共有する必要は無い。逆に言えば、**生成側が新しく分岐に使う名前を覚えたら、
// その名前はそのときに apicontract へ移す**。
const (
	MiddlewareCSRF = apicontract.MiddlewareCSRF

	MiddlewareCORS = "cors"
	MiddlewareAuth = "auth"
)

// CORS は CONVENTIONS の CORS 規約(config の文字列表現をそのまま持つ)。
type CORS struct {
	AllowOrigin      string `json:"allow_origin,omitempty"`
	AllowMethods     string `json:"allow_methods,omitempty"`
	AllowHeaders     string `json:"allow_headers,omitempty"`
	ExposeHeaders    string `json:"expose_headers,omitempty"`
	AllowCredentials bool   `json:"allow_credentials,omitempty"`
	MaxAge           int    `json:"max_age,omitempty"`
}

// CommonErrorSchema builds the schema, with an example, of the error body every
// endpoint shares. describe hands it the application's error type
// (restkit.ErrorEnvelope in this template) and puts the result in
// Conventions.CommonError.
func CommonErrorSchema(t reflect.Type) *Schema {
	s := SchemaFromType(t)
	if s != nil {
		s.Example = ExampleFromType(t, nil, ExampleOptions{})
	}
	return s
}
