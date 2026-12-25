# Ensoriaフレームワーク プロジェクトテンプレート

`encli install [directory_name]`でインストールされるプロジェクトのテンプレートです。

現在実装中。

テストするためにpublicにしてあります。

フレームワークが出来上がるのを楽しみにしてくださいね！

## Seeding with multiple locales

`encli seed --locale` selects the default Faker `f` passed to `Seed(f faker.Faker) ([]T, error)`. It defaults to `en_US`. To combine locales in the same Seeder or to use a different locale for later records, keep `f` as the default and create a separate Faker with `faker.CreateWithLocale`.

This Seeder uses the default locale and `ja_JP` for two fields in the same record. The additional Faker reports template failures through `WithRenderErrorHandler`. Returning those errors from `Seed` lets the runner stop before clearing or writing any table.

```go
package seeder

import (
	"errors"

	"github.com/ensoria/gofake/pkg/faker"
	"github.com/ensoria/gofake/pkg/faker/provider/locale/ja_JP"
)

type localizedName struct {
	DisplayName  string `db:"display_name"`
	JapaneseName string `db:"japanese_name"`
}

type nameSeeder struct{}

func (*nameSeeder) TableName() string { return "localized_names" }

func (*nameSeeder) Seed(f faker.Faker) ([]localizedName, error) {
	var renderErrors []error
	jp := faker.CreateWithLocale(ja_JP.New(), faker.WithRenderErrorHandler(func(err error) {
		renderErrors = append(renderErrors, err)
	}))
	row := localizedName{
		DisplayName:  f.Person().Name(),
		JapaneseName: jp.Person().Name(),
	}
	if err := errors.Join(renderErrors...); err != nil {
		return nil, err
	}
	return []localizedName{row}, nil
}
```

Register the Seeder with `seeder.Add` from `github.com/ensoria/encli/pkg/seeder`, passing the directory name of its module. The runner handles render errors from `f`.

## HTTP エンドポイントの書き方（`restkit.Endpoint`）

HTTP エンドポイントは [`restkit.Endpoint[Req, Res]`](internal/plamo/restkit/endpoint.go) として宣言します。
`Req` がリクエストボディの型、`Res` が成功時レスポンスボディの型です。ボディを持たないエンドポイントは
どちらにも `restkit.NoBody` を使います。

### 最小構成

**必須なのは `Handle` だけ**です。次のエンドポイントはこれだけで動きます。

```go
func NewGet(svc service.UserService) *restkit.Endpoint[restkit.NoBody, dto.GetUser] {
	return &restkit.Endpoint[restkit.NoBody, dto.GetUser]{
		Handle: func(r *rest.Request, _ *restkit.NoBody) (*rest.Result[dto.GetUser], error) {
			return rest.NewResult(&dto.GetUser{ID: 1, Name: "hoge"}), nil
		},
	}
}
```

### フィールドの分類

残りのフィールドは3種類に分かれます。**ドキュメントを生成しないプロジェクトは、
「ドキュメント専用」の欄をすべて省略できます**（動作は一切変わりません）。

| 分類 | 意味 | フィールド |
|---|---|---|
| **必須** | 無いと動かない | `Handle` |
| **任意（動作に影響）** | 省略は「そうしない」という選択 | `Success` / `Produces` / `BodyRules` / `PathRules` / `QueryRules` / `Security` |
| **任意（ドキュメント専用）** | 生成器だけが読む。省略しても動作は同じ | `Summary` / `Description` / `FieldDocs` / `Task` / `AlsoRead` / `Related` / `IDPrefix` / `ResponseHeaders` / `Errors` / `Behavior` |
| **条件付き必須** | 下記参照 | `Responses` |

とくに紛らわしい2つに注意してください。

- **`ResponseHeaders` はヘッダを送りません。** ドキュメントに載せるだけです。
  実際に送るのは `Handle` の中の `rest.WithHeader(...)` です。
- **`Errors` はステータスを決めません。** 実際のステータスは `Handle` が返すエラー
  （`restkit.HTTPError` を実装したもの）で決まります。`Errors` はそれを文書化するだけです。

### 条件付き必須: `Responses`

`Handle` が `Success` **以外**のステータスを返し得る場合、そのステータスは `Responses` に宣言が必要です。

```go
Success: http.StatusCreated,
Responses: []restkit.ResponseSpec{
	{Status: http.StatusAccepted, When: "The user was queued for asynchronous creation"},
},
// Handle の中:
return rest.NewResult(&user, rest.WithStatus(http.StatusAccepted)), nil
```

宣言していないステータスを返すと、**`go test` のバイナリでは `ENV` に関係なく必ず失敗します**
（アプリのプロセスでは local / test / development で失敗し、staging / production では
エラーログを出しつつそのステータスを返します）。

これは「ドキュメント専用の宣言は書き忘れる」という問題への対策です。書き忘れが静かな
ドキュメント乖離ではなく、テストで落ちる欠陥になります。

#### Where the check fails, and why the tests come first

The check has two storeys:

| Where | When an undeclared status fails |
|---|---|
| A `go test` binary | **Always**, whatever `ENV` says |
| A server or scheduler process | When `ENV` is `local`, `test` or `development` |

The first storey is what makes the promise above hold. `restkit` reads
`testing.Testing()` when it initialises, so **a test binary checks declarations
by default**: an endpoint suite inherits the check without switching anything
on, including one that calls `ctrl.Handle(r)` directly and starts no process,
and including a suite written long after this was decided. A forgotten
declaration therefore fails in the place a defect is supposed to surface, with a
message that names the missing status:

```
[PANICKED] undeclared success status 202: declare it in Endpoint.Success or
Endpoint.Responses so the generated documentation matches the implementation
```

That message matters as much as the failure. Without the check, a test that
asserts on the status fails with `Expected 202 to equal 200` — which reads as
"the handler returns the wrong status" and sends you to fix the handler, while
the actual defect is the missing declaration. A test that does not assert on the
status does not fail at all.

The second storey is the same check reaching a developer running the server by
hand, and there `ENV` governs it: a production process must keep serving the
request and leave a record, rather than fail it over a documentation defect. The
process setting is applied at startup, after the default, so a test that
deliberately boots an application with `ENV=production` gets production
behaviour — it asked for it.

#### Alert on the drift record in production

In staging and production nothing fails, so that one error record is the only
sign the generated documentation no longer matches the implementation. **Make it
an alert.** It carries a stable field to match on, next to the method, path and
status it drifted with:

```json
{"level":"ERROR","msg":"undeclared success status 201: ...","method":"POST",
 "path":"/order","status":201,"type":"declaration_drift_log"}
```

Alert on `type = "declaration_drift_log"` — matching the message text instead
would break the next time the wording changes. Every record this template writes
deliberately carries the same field; the full list is in
[What to alert on](#what-to-alert-on) below.

To fix one when it fires: take the `method` and `path` from the record, find that
endpoint, and declare the status the record names — as `Success` if it is the
endpoint's ordinary answer, or as an entry in `Responses` if it is one of
several. Then regenerate the documentation. Nothing else has to change: the
handler was already returning that status, and callers were already receiving
it. What was missing was the declaration the documentation is generated from.

#### What to alert on

Every record worth searching for carries a stable `type`, so an alert can be
written against a value rather than against a sentence somebody will reword. The
levels below are what the application actually logs at, and they are not the same
question as what should page somebody: **an ERROR that fires once an hour is
noise, and a WARN that suddenly fires a thousand times is an incident.**

| `type` | Level | What happened | Page? |
|---|---|---|---|
| `panic_log` | ERROR | A request failed for a reason nobody anticipated, a panic in the middle of a streamed body included; `outcome` says what the client got | **Yes** |
| `nil_response_log` | ERROR | A handler or middleware answered with no response; the endpoint answers 500 | **Yes** |
| `response_encode_failed_log` | ERROR | A response body could not be encoded, or named a media type nothing writes; the client got a 500 | **Yes** |
| `response_func_failed_log` | ERROR | A function the pipeline builds its own timeout, 500 or 415 answer with returned nothing; the client got rest's default answer | **Yes** |
| `pipeline_failure_log` | ERROR | The pipeline reported a failure of a kind this application has no record for yet | **Yes** |
| `stream_failed_log` | ERROR | A streamed body returned an error while its client was still there | On a rate |
| `subscriber_panic_log` | ERROR | A broker message handler panicked | **Yes** |
| `session_store_unavailable_log` | ERROR | The session store could not be asked about a cookie | **Yes** |
| `session_not_created_log` | ERROR | A caller with a good token was not given a session | **Yes** |
| `session_not_ended_log` | ERROR | A sign-out did not take effect; the session still works | **Yes** |
| `declaration_drift_log` | ERROR | The generated documentation no longer matches the code | On a trend |
| `authorization_drift_log` | ERROR | An endpoint's resource check and its declaration disagree | **Yes** |
| `initiator_claims_unencodable_log` | ERROR | Claims could not be written as JSON and were left off what was published or enqueued | On a trend |
| `upgrade_origin_denied_log` | WARN | A WebSocket upgrade was refused for where it came from | On a rate |
| `ws_recheck_unavailable_log` | WARN | The store behind an open WebSocket connection's credential could not be asked about it; the connection was kept | On a rate |
| `initiator_header_malformed_log` | WARN | A message or job carried an unreadable record of who started it; it was handled as `unknown` | On a rate |
| `mb_initiator_not_carried_log` | WARN | At startup: the broker cannot carry metadata, so who started the work is not sent | No |
| `cross_origin_denied_log` | WARN | A state-changing request was refused for where it came from | On a rate |
| `replaced_session_kept_log` | WARN | A session left behind by a new sign-in could not be ended | No |
| `session_rejected_log` | INFO | A request presented a session cookie that no longer resolves | No |
| `ws_credential_invalid_log` | INFO | A WebSocket connection was closed with 4401: its credential no longer holds | No |
| `ws_connection_forbidden_log` | INFO | A WebSocket connection was closed with 4403: its caller no longer meets the channel's conditions | No |
| `initiator_claim_dropped_log` | INFO | A claim arrived that this application does not carry, and was dropped (once per name) | No |
| `access_log` | INFO | One request the HTTP pipeline answered, with what the client was sent | No |

Several of these deserve a word about why they sit where they do.

**`authorization_drift_log` pages, while `declaration_drift_log` only trends.**
Both mean a declaration and the code disagree, but the consequences are not
comparable. A status nobody declared is served correctly and documented wrongly.
A resource check nobody ran is a rule the endpoint promises and does not apply —
which, in the direction that matters, is one endpoint serving everybody. The
request is refused with a 500 either way, so the caller is safe; what the record
tells you is that an endpoint is broken right now. See
[Rules only the resource can settle](#rules-only-the-resource-can-settle) for
what the two kinds of record mean and how to fix each.

**`session_store_unavailable_log` is the outage; `session_rejected_log` is
Tuesday.** They are separate types rather than one type with a reason field
precisely so the alert does not depend on getting a filter right. A stale cookie
is ordinary — a session expired, or somebody signed out on another device — and
nobody should ever be woken for it. A store that cannot be reached signs nobody
out (deliberately: see the Cookie authentication section) but means every cookie
is being treated as unverifiable, which is an outage in progress.

**`session_not_ended_log` outranks `session_not_created_log` in practice.** Both
mean the store stopped answering, but a failed sign-out leaves a caller
*believing* they are signed out while their session still works — on a shared
machine, that is the failure with a person on the other end of it.

**`cross_origin_denied_log` and `upgrade_origin_denied_log` are rate alerts, not
event alerts.** A handful is ordinary: a frontend deployed on an origin nobody
added to `CORS_ALLOW_ORIGIN` produces them until someone does. What is worth
knowing is a sudden stream from origins nobody recognises — for the upgrade one
especially, since a refused upgrade is the shape a cross-site WebSocket
hijacking attempt takes.

**`replaced_session_kept_log` is a leak, not a failure.** Signing in again from
the same browser could not end the session it replaced. The record left behind is
unreachable from that browser and expires on its own, so nothing is broken; a
steady stream of them says the store is unhealthy, and one now and then says
nothing at all.

**`ws_recheck_unavailable_log` is the outage seen from connections already
open.** It covers both stores an open connection is asked about again — the
session store and the API key store — and its `scheme` says which. When the
session store cannot be reached, new requests are what
`session_store_unavailable_log` reports, and that is the one to page on. This one
says the open WebSocket connections are affected too: they are kept, since an
outage says nothing about anybody's credential, and asked about again at the next
interval. It comes once per connection per interval, so its volume follows how
many connections are open, not how bad the outage is — alert on its rate, not on
a count.

An API key store that cannot be reached — the built-in one in Redis or a
database (`AUTH_KEYSTORE`), or a `KeyStore` of your own — has no record of its
own on the HTTP side: a request presenting a key is answered with a 503 and
nothing else is logged. Watch `access_log` for `status_code` 503 with `outcome`
`completed` to see it: the timeout's 503 says `timed_out` instead.

**`ws_credential_invalid_log` and `ws_connection_forbidden_log` are Tuesday.** A
token expired under an open connection, somebody signed out on another tab, a
key lost a scope: the connection was ended the way it should be. Most
`ws_credential_invalid_log` records are tokens reaching their `exp` — every
connection opened with a token ends that way — so their number follows how many
such connections are open and how long tokens last. What is worth a look is a
burst among the records whose `scheme` is `session` or `apiKey`: a store that
suddenly answers "not found" for everybody — a Redis that restarted empty, a
flushed table — has every connection it backs closed within one recheck
interval. Nothing else in this table pages for that, because the store is
answering.

**The failure records say what the client got, in `outcome`.** `panic_log`,
`nil_response_log`, `stream_failed_log`, `response_encode_failed_log`,
`response_func_failed_log` and `pipeline_failure_log` all carry it. The pipeline
catches every one of these failures itself, panics included (no middleware
recovers them; `globalMiddlewareChain` in
[internal/app/http/global_middlewares.go](internal/app/http/global_middlewares.go)
says why), so `outcome` is what it knows the client received, and the
`access_log` of the same request says the same. `default_response` is the one
value only the failure records carry: the access log says how the answer ended,
not which response it was.

| `outcome` | What the client got |
|---|---|
| `internal_error` | The 500 |
| `aborted` | The status and part of a streamed body, then a cut connection |
| `timed_out` | The timeout's 503, sent before the failure: the handler kept running and failed afterwards |
| `client_gone` | Nothing more: the client had left |
| `default_response` | rest's default answer, in place of one a response function failed to build |

`outcome = "aborted"` finds every response that was cut short, whichever kind of
failure cut it. A stream that failed because its client went away is not
recorded at all: that is how an event stream ordinarily ends, when a browser tab
closes. A panic is recorded whoever was listening.

**`access_log` is written once the answer has been written, with what the client
was sent.** It is the pipeline's `OnServed` (`logServed` in
[internal/app/http/logging.go](internal/app/http/logging.go)), so it holds the
500 that replaced a body that could not be encoded, the timeout's 503 and a
stream cut short, not what the handler returned. Its fields are `method`, `path`
(without the query string, which can carry secrets), `status_code`, `outcome`,
`duration_ms`, `bytes` (the body bytes written: 0 for HEAD), `remote_addr` and
`user_agent`. It stays at INFO whatever happened: a failure has its own ERROR
record above, and raising this one too would fire every failure's alert twice.

> **⚠ `status_code` is the status sent, and a streamed response that failed after
> its first byte has the status it started with — 200 most often.** That is what
> the client received before the connection was cut. **Count failed requests by
> `outcome`, not by `status_code` alone.**

| `outcome` | What the client got |
|---|---|
| `completed` | The response, written to its end. This is not "succeeded": a 404 or a 500 the handler returned completed too |
| `internal_error` | The pipeline's 500, in place of the handler's answer |
| `aborted` | A cut connection: part of a streamed body, or nothing at all (`status_code` 0) |
| `timed_out` | The timeout's 503 |
| `client_gone` | Nothing more: the client had left before the answer ended. One that left while its handler was still running was sent nothing, and `status_code` is 0 (with `HTTP_HANDLER_TIMEOUT` set, as it is by default); otherwise `status_code` is what was written to the connection it left |

A request failed on this side when its `outcome` is `internal_error`, `aborted`
or `timed_out`, or when it is `completed` with a `status_code` of 500 or more.
Leave `client_gone` out of an error rate: a closed tab, a cancelled fetch and the
end of every event stream look like that, and say nothing about the server. A
panic is in `panic_log` whoever was listening.

The access log covers every request the HTTP pipeline answers, the 404 of a path
no endpoint is at included. Two kinds of request never reach the pipeline and are
not in it: those `http.ServeMux` answers with a 307 for an unclean path (`//`,
`.` or `..`; the request it redirects to is recorded), and WebSocket handshakes,
which the WebSocket router answers on its own.

**`stream_failed_log` is a rate alert; the other failure records page.** A nil
response, a body that cannot be encoded and a broken response function are
defects in this code, and every request down that path fails the same way. A
stream that returns an error may be reading from an outside API or storage that
failed under it, so one alone says little; a sudden stream of them says the
source is down. `pipeline_failure_log` means rest reported something new after
an upgrade: the record carries the `kind`, and `logPipelineFailure` in
[internal/app/http/logging.go](internal/app/http/logging.go) wants a case for it.

A failure in building or writing the timeout's 503 comes without the request,
since the handler may still be using it: that record has no `method`, `path` or
`remote_addr`.

**`initiator_header_malformed_log` names a producer that broke the convention.**
The message or job was handled anyway, as `unknown`, so nothing failed; what was
lost is who started it. The record carries the `source` (the channel or the job)
and what was wrong, never the values. A steady rate from one source is a
producer to talk to.

**`initiator_claim_dropped_log` answers "why is the claim missing?".** Another
service sent a claim this application does not list, and it was dropped — which
is the rule working, not a fault. It is written once per claim name per process,
so it cannot flood; look for it when a handler does not see a claim you expected,
and add the name to the list if you meant to read it.

### Request bodies

An endpoint declared with `restkit` accepts a JSON request body
(`application/json`) and nothing else. The pipeline checks the body's
`Content-Type` before the endpoint runs, and answers any other media type with a
415 in the same error envelope as every other error, listing what the endpoint
accepts in `Accept-Post` (or `Accept-Patch`):

```
# HTTP/1.1 415 Unsupported Media Type
# Accept-Post: application/json
# {"error":{"code":"unsupported_media_type","message":"the request body is not in a media type this endpoint accepts"}}
```

- **The caller is judged first.** A caller the endpoint's `Security` refuses is
  answered with that 401 or 403, not with the 415, so nobody the endpoint does
  not serve learns what it would accept.
- **A body that is JSON and does not parse is a 400** (`not_parsable`): the
  media type was right, the content was not.
- **A `+json` type is not JSON for this check.** `application/merge-patch+json`
  carries JSON, but means something of its own, and is refused with a 415.
- **A body without a `Content-Type` is refused too.** The pipeline takes it for
  `application/octet-stream`; send the header with every JSON body.
- A request without a body is not checked.

An endpoint that takes another media type, a file upload for one, is not
declared with `restkit` today. Write it as a plain `rest.Controller` that
implements `rest.BodyTypes`; the `rest` README's "Request Bodies" section shows
how.

### Paths, methods and HEAD

A request no endpoint takes is answered by the pipeline itself, in the same
error envelope as every other error:

```
# GET /nope
# HTTP/1.1 404 Not Found
# {"error":{"code":"not_found","message":"no endpoint is served at this path"}}

# DELETE /users/1 (the module at /users/{id} answers GET and PATCH)
# HTTP/1.1 405 Method Not Allowed
# Allow: GET, HEAD, PATCH
# {"error":{"code":"method_not_allowed","message":"the endpoint at this path does not answer this method"}}
```

- **The 404 goes through the global middlewares**, CORS included, so a browser
  can read it, and it is in the `access_log`. A request whose credential does not
  hold is refused with the 401 first, before any path is looked for.
- **The 405 comes after the global middlewares and the module's own**, and lists
  the methods the module answers in `Allow`. No endpoint's `Security` is
  consulted, since no endpoint answers the method.
- **HEAD is answered by the GET endpoint**, with the headers GET would get and no
  body. The endpoint has nothing to do for it, and its `Security` applies as for
  GET; the `access_log` says `bytes` 0. A streamed body is not run for HEAD, so
  the headers it would set as it starts are not sent, and a stream that would
  fail before its first byte is answered 200 to HEAD.
- **A module meant to answer the root path alone is registered at `/{$}`.** The
  404 is registered at `/`, and a module at `/`, or at `/{name...}`, which takes
  the same requests, would take every path: the server refuses to start, saying
  so.

### 誰が呼べるか: `Security`

**宣言しないエンドポイントは「要認証」になります。** 検証済みの呼び出し元が無ければ
アダプタが 401 を返します。認証について何も考えなかったエンドポイントは、開くのではなく
閉じる側に倒れます。

そのため、**公開エンドポイントは公開だと明示的に書く必要があります**。

```go
// 公開: 誰でも呼べる
Security: &restkit.SecuritySpec{Public: true},

// 要認証 + スコープ: 宣言したスコープを「すべて」持つ呼び出し元だけ通す
Security: &restkit.SecuritySpec{Scopes: []string{"users:write"}},

// 資格情報の種類も限定する場合
Security: &restkit.SecuritySpec{
	Schemes: []string{authkit.SchemeJWT},
	Scopes:  []string{"users:write"},
},

// 宣言なし = 要認証(スコープの指定は無し)
```

判定はこうなります。

| 状況 | 応答 |
|---|---|
| `Public: true` | 呼び出し元の有無に関わらず処理する |
| 呼び出し元が未認証 | **401** `unauthenticated` |
| 呼び出し元は認証済みだがスキームが不一致 | **403** `forbidden` |
| 呼び出し元は認証済みだがスコープ不足 | **403** `forbidden` |

401 と 403 は別の意味です。401 は「あなたが誰か名乗ってください」、403 は「あなたが誰かは
分かった上で、それはできません」です。403 のときに資格情報を付け直しても結果は変わりません。

この判定は**検証よりも先**に走ります。未認証の呼び出し元に、どんなフィールドがあり
どう制約されているかを教えないためです。

`Scopes` は文書化のためだけの宣言ではなく、実際に強制されます。書けば動作が変わるので、
書き忘れても気づかない、ということが起きません。

> **認証の設定が要ります。** 要認証のエンドポイントが1つでもあるのに**呼び出し元を検証
> できるものが何も無い**と、アプリケーションは起動時に停止します。全リクエストを拒否し
> 続ける設定ミスを、最初のリクエストではなく起動時に潰すためです。
> 同様に、`Schemes` で限定した資格情報を検証できない場合も停止します。
> ローカル開発用の既定値は `internal/config/.env` に入っています。

> **`Public` admits everyone, so it cannot carry conditions.** A public endpoint
> is served before `Schemes` and `Scopes` are looked at, so a declaration with
> both would read as protected and serve everybody — and the generated documents
> would show it as public, the scopes nowhere. The application refuses to start
> on one instead, naming each endpoint by method and path. Drop `Public` to
> require the conditions, or drop the conditions to serve everyone. `Public` with
> `Resource` is refused for the same reason, and a WebSocket channel is held to
> the same rule (see [WebSocket channels](#websocket-channels)).

> **生 Controller には効きません。** `Security` は `restkit.Endpoint` のアダプタが評価します。
> `rest.Controller` を自分で実装した場合はこの判定を通らないので、認可は自分で書く必要が
> あります。テンプレート内のコントローラはすべて型付きエンドポイントです。

### Scopes, and what one scope stands for

An endpoint declares the **concrete permissions it needs** and nothing else:

```go
Security: &restkit.SecuritySpec{Scopes: []string{"orders:write"}},
```

It does not list the broader scopes that ought to reach it. That an `admin`
caller may write orders is a fact about your permission model, not about this
endpoint, and writing it into every endpoint that `admin` should reach is how
the two drift apart. Two different sets are at work, and keeping them apart is
what makes the rest of this section simple:

| | Where it is written | What it means |
|---|---|---|
| **Requirement** | the endpoint declaration | what a caller must satisfy. Several scopes means **all** of them |
| **Holding** | the token, API key or session | what the caller carries. **This** is what gets expanded |

Expansion applies to what a caller holds, never to what an endpoint requires.

#### The implication table

`internal/app/auth/scopes.go` is where an application says which scope stands
for which others:

```go
var scopeImplications = map[string][]string{
	"admin": {"orders:read", "orders:write", "users:read", "users:write", "announcements:write"},
}
```

Only the left-hand side is a scope anybody is issued; the right-hand side is what
endpoints declare. So a caller holding `admin` alone satisfies an endpoint asking
for `orders:write`, without `admin` appearing in that endpoint's declaration:

| Caller holds | Effectively holds | Endpoint requires `orders:write` |
|---|---|---|
| `admin` | `admin`, `orders:read`, `orders:write`, `users:read`, `users:write`, `announcements:write` | 200 |
| `orders:write` | `orders:write` | 200 |
| `orders:read` | `orders:read` | **403** |

The worker's and the scheduler's admin scopes (`worker.jobs:*`,
`scheduler.tasks:*`) are deliberately not in `admin`'s row: operating the
background machinery is a different role from administering the application's
data. List them there if your admin is also the operator.

Chains work — give `manager` a row of its own and `admin: {"manager"}` reaches
everything `manager` reaches — because the alternative is copying the
right-hand side upwards, and a copy nobody updates leaves "`admin` without what
`manager` may do" as a silence rather than a failure. The closure is resolved
once, at startup, so a chain of any length costs a request exactly what a single
step costs. **A cycle refuses to start**, naming the route that closes it:
`a -> b -> a` says two names mean one permission, which is a table to fix rather
than a shape to support.

The table is Go rather than configuration on purpose. It is an authorization
policy: it goes through the compiler and through review, and it changes in the
same commit and the same deployment as the endpoints whose scopes it talks
about. In the environment it would become possible for `admin` to mean one thing
in staging and another in production — by accident, and without a diff.

#### It is checked when the request is judged, not when the credential is made

Nothing is expanded into a token or into a session. `Principal.Scopes` stays
exactly what the credential carried, and a session records that; the policy is
applied at the moment a requirement is checked, by `Principal.SatisfiesScopes`.

Two consequences, both of them the point:

- **Editing the table reaches credentials that already exist.** Add a row and
  the tokens in circulation and the browsers already signed in are covered from
  their next request. Remove one and the permission is gone just as promptly.
- **A session is not a snapshot of a permission model.** It stores `admin`, not
  what `admin` meant on the day it was created.

`SatisfiesScopes` is deliberately not called `HasScopes`: the answer is not
"does the credential list these", and a name that said so would invite somebody
to write the literal comparison by hand — which is the one way to end up judging
a caller on an unexpanded set. To see both halves, ask the caller:

```go
principal.Scopes            // ["admin"] — what arrived
principal.EffectiveScopes() // ["admin", "orders:read", ...] — what it satisfies
```

#### Expanding in the identity provider instead

Leaving `scopeImplications` empty is a real configuration, not an omission: the
application then judges callers on exactly the scopes their credentials carry.
That is the right choice when the identity provider already resolves roles into
scopes — Keycloak's role-to-scope mapping, for instance — and it is how this
template behaves before you edit the table.

| | Expand in the identity provider | Expand here |
|---|---|---|
| Reaches API keys and sessions | No — only tokens it issues | **Yes**, one table for every scheme |
| Where the policy is reviewed | The identity provider's configuration | Your repository, beside the endpoints |
| Who can change it | Whoever administers the IdP | Whoever can merge a pull request |
| Several services, one policy | **Yes**, issued once and shared | Each service keeps its own copy |

Choose the identity provider when the permission model is shared by several
services and administered as identity. Choose the table here when the model is
this application's own, when API keys or sessions carry permissions too, or when
you want the policy to move with the code that enforces it. Nothing stops you
from doing both, as long as you do not express the same implication twice.

#### Naming, wildcards, and writing your own expander

`resource:action` (`orders:write`) is the recommended shape for the scopes **your
application declares**. It is a convention rather than a rule, and it is not
enforced: scopes arriving in a token are opaque strings, and real identity
providers do not agree on a shape — `openid` and `profile` from OIDC,
`read:users` from Auth0, whole URLs from others.

**There are no wildcards.** `orders:*` matches nothing, and the right-hand side
of the table lists concrete scopes. How a scope is interpreted is part of a
protocol shared with the identity provider and with every other service holding
the same token; adding a non-standard meaning to it makes this application
disagree with all of them about what a credential permits.

A project that finds the enumeration tedious has a seam rather than a wildcard.
`authkit.ScopeExpander` has one method, and anything satisfying it can be handed
to `middleware.Auth` in place of the table:

```go
// prefixExpander lets "orders:*" stand for every orders scope a caller could
// need, without teaching the comparison itself about wildcards.
type prefixExpander struct{ known []string }

func (e prefixExpander) Expand(held []string) []string {
	expanded := slices.Clone(held)
	for _, scope := range held {
		prefix, ok := strings.CutSuffix(scope, ":*")
		if !ok {
			continue
		}
		for _, candidate := range e.known {
			if strings.HasPrefix(candidate, prefix+":") && !slices.Contains(expanded, candidate) {
				expanded = append(expanded, candidate)
			}
		}
	}
	return expanded
}
```

Note what has and has not changed. The comparison an endpoint's requirement goes
through is still exact equality; what varies is only the set the caller is
judged to hold. Keep `Expand` free of side effects and stable in its ordering —
the result reaches the generated documentation, which has to come out the same
on every run.

### Rules only the resource can settle

Some rules cannot be decided before the data is read. "Only the owner of the
order may update it" is not a fact about the caller, and no declaration made up
front can settle it.

The decision therefore happens inside the handler — and a decision inside a
handler is exactly the kind that quietly stops matching the documentation. So
the declaration holds a reference to the very predicate the handler runs, and
the adapter refuses to serve a success the predicate never approved:

```go
// The declaration: what the rule is, and what decides it.
var orderOwnerCheck = restkit.NewResourceCheck[dto.Order](
	"Only the caller the order belongs to can update it.",
	func(p *authkit.Principal, order *dto.Order) bool {
		return service.IsOwner(p.Subject, order)
	},
)

Security: &restkit.SecuritySpec{
	Scopes:   []string{"orders:write"}, // may write orders at all
	Resource: orderOwnerCheck,          // may write *this* order
},

// The handler: authorize as soon as the resource exists, before answering.
order, err := svc.FindOrder(id)
if err != nil {
	return nil, err
}
if err := restkit.Authorize(r, order); err != nil {
	return nil, err
}
```

A refused caller gets the same 403 a missing scope produces. That is deliberate:
neither is something presenting the credential again would fix, so a caller has
nothing to do with the difference.

`PUT /order/{id}` in the order module is this worked example, including the test
that matters — a caller holding **every scope the endpoint declares**, refused
because the order is somebody else's.

#### Trying both of them against a running server

Order 1 belongs to `alice` and order 2 to `bob`, so a local checkout can
exercise the scope policy and the resource rule together. `encli auth token`
mints tokens for `local` and `test` with `AUTH_MODE=hs256`:

```sh
ALICE=$(encli auth token --sub alice --scope orders:write)
ADMIN=$(encli auth token --sub alice --scope admin)      # no orders:write at all
BOB=$(encli auth token --sub bob --scope orders:write)
BODY='{"amount":1500,"status":"paid"}'

# The owner, holding the scope the endpoint asks for.
curl -X PUT localhost:8080/order/1 -H "Authorization: Bearer $ALICE" \
  -H 'Content-Type: application/json' -d "$BODY"
# 200 {"id":1,"ownerSubject":"alice","amount":1500,"status":"paid"}

# The same caller holding only admin. Nothing in the endpoint mentions admin;
# the implication table is what lets this through.
curl -X PUT localhost:8080/order/1 -H "Authorization: Bearer $ADMIN" \
  -H 'Content-Type: application/json' -d "$BODY"
# 200

# A caller holding every scope the endpoint declares — and not the owner.
curl -X PUT localhost:8080/order/2 -H "Authorization: Bearer $ALICE" \
  -H 'Content-Type: application/json' -d "$BODY"
# 403 {"error":{"code":"forbidden","message":"this operation is not allowed for the caller"}}
```

The third one is the one to sit with. `alice` is authenticated, holds
`orders:write`, and is refused — because the scope answered "may write orders"
and the order answered "not this one".

#### Where the predicate belongs

In your domain. What "owner" means is part of the order's specification, and an
authorization framework has no business defining it. `service.IsOwner` is the
whole definition, and it takes a subject rather than a `*authkit.Principal`:

```go
func IsOwner(subject string, order *dto.Order) bool {
	return order != nil && subject != "" && order.OwnerSubject == subject
}
```

Keeping the authorization framework out of that signature is what lets the rule
be read, tested and reused without it. The declaration above is the one place
that knows a verified caller is identified by a `Subject`.

#### Forgetting the call is not a silent failure

An endpoint that declares a `Resource` and answers with a success that no check
approved is refused with a 500 and an `authorization_drift_log` record. **This is
on in production as well.** A declaration promising that only the owner may update
an order, with a handler that forgot to ask, is an endpoint serving everyone —
which is not a documentation problem to be logged and moved past.

The mirror case is caught too: calling `Authorize` where nothing is declared, or
with a type the declared predicate does not take. It is far less dangerous — the
handler is stricter than the document, not laxer — and it is still refused,
because there is no answer `Authorize` could give instead. Returning "allowed"
would let a handler serve a resource it believes was checked, and returning
"refused" would turn a wiring mistake into a denial for a legitimate caller.

| The record says | What happened | What to do |
|---|---|---|
| `never ran` | The declaration promises a check the handler skipped | Call `restkit.Authorize` with the resource before returning, or drop `Resource` if the rule is not real |
| `does not declare` | The handler ran a check the endpoint does not mention | Add `Resource` so the documentation states the rule, or stop calling `Authorize` |
| `but the handler passed` | The check is declared for another type | Hand `Authorize` the type the predicate takes |

Two combinations cannot mean anything and are refused **at startup** rather than
on a request: a `Public` endpoint carrying a `Resource` (there is no caller for
the rule to be about), and a declaration whose scheme nothing can verify.

#### One rule per endpoint

Calling `Authorize` again runs the same rule on another resource, which is what
a handler loading a list wants. An endpoint needing two genuinely different rules
is asking to be two endpoints, and this deliberately does not help it stay as
one.

#### Deciding whether to hide that the resource exists

Answering 403 for somebody else's order tells the caller that the order exists.
Answering 404 instead hides it, and hides your own users' mistakes with it. This
template does not choose for you, because the answer is not general. Ask:

- **Is the identifier guessable?** Sequential ids leak a great deal under 403 —
  a competitor can count your orders. Opaque ids leak nothing they did not
  already have.
- **Is existence itself sensitive?** Whether a *user* exists usually is; whether
  an *order id* exists usually is not.
- **Would 404 send a legitimate caller down the wrong path?** Somebody who
  mistyped one digit of their own order id is helped by 403 and misled by 404.

If you choose 404, return it from the handler in place of the `Authorize` error
and keep the shape identical to a genuine miss — a 404 that differs in wording,
timing or headers hides nothing.

#### Rules that read a claim

A rule can be about something the credential carried rather than about who the
caller is — how much this caller may approve, which organisation they belong to.
`POST /order/{id}/approval` in the order module is the worked example: approving
is a staff action, so ownership says nothing about it, and what decides it is a
claim the identity provider asserts.

The claim is read **in the declaration**, which then hands the domain a plain
value:

```go
// The declaration: it knows about credentials, so it is where a claim is read.
var orderApprovalCheck = restkit.NewResourceCheck[dto.Order](
	"Only a caller whose approval limit covers the order's amount can approve it.",
	func(p *authkit.Principal, order *dto.Order) bool {
		limit, ok := p.Claims.Number("approval_limit")
		return ok && service.WithinApprovalLimit(limit, order)
	},
)

// The domain: what "within the limit" means, with no framework in sight.
func WithinApprovalLimit(limit float64, order *dto.Order) bool {
	return order != nil && order.Amount <= limit
}
```

That is the same split `IsOwner` uses above, for the same reason: the predicate
in your domain takes the values it reasons about, not the caller object.

A caller whose token carries no `approval_limit` is refused, and so is one whose
token carries it as the string `"1500"`. Both mean the same thing — this caller
has not been given a limit — and the `ok` is what keeps them from meaning
anything else.

##### Trying it against a running server

Order 1 costs 1000 and order 2 costs 2000, so one limit demonstrates both
answers. `--claim-json` is what mints a token whose claim is a **number**, the
way an identity provider issues it:

```sh
STAFF=$(encli auth token --sub dana --scope orders:write --claim-json approval_limit=1500)

# Within the limit.
curl -X POST localhost:8080/order/1/approval -H "Authorization: Bearer $STAFF"
# 200 {"id":1,"ownerSubject":"alice","amount":1000,"status":"approved"}

# Above it. Same caller, same scope, different order.
curl -X POST localhost:8080/order/2/approval -H "Authorization: Bearer $STAFF"
# 403 {"error":{"code":"forbidden","message":"this operation is not allowed for the caller"}}

# The same limit as a string, which is what a misconfigured mapper produces.
STRING=$(encli auth token --sub dana --scope orders:write --claim approval_limit=1500)
curl -X POST localhost:8080/order/1/approval -H "Authorization: Bearer $STRING"
# 403 — "1500" is not a number, and the rule does not guess that it meant one
```

The last one is worth running once. It is the failure this whole section is
about, and it looks identical to "not allowed" from the outside — which is why
the type is checked here rather than assumed.

##### Reading claims

`Claims` are read through accessors rather than by asserting on the map:

```go
org, ok := p.Claims.String("org")
level, ok := p.Claims.Int("level")           // Number for one that may be fractional
verified, ok := p.Claims.Bool("email_verified")
roles, ok := p.Claims.StringSlice("roles")
```

**They exist because a claim's type is not the type you wrote.** A claim that
reached this application through JSON — a verified token, a session restored from
the store — arrives in JSON's type system: every number is a `float64` and every
array a `[]any`, so `p.Claims["level"].(int)` never succeeds. It fails by
refusing a caller who should have been allowed, which is the quietest way an
authorization rule can be wrong. A caller a `KeyStore` built in Go keeps its Go
types instead. The accessors read both, so a rule does not have to know which
kind of caller it is looking at.

- **`ok` is false when the claim is absent *or* holds something else.** For a
  rule that is the same answer — deny — so the two are not distinguished. Read
  the map directly (it is a plain `map[string]any`) to tell them apart, or to
  reach a shape the accessors do not cover, such as a nested object.
- **Nothing is converted between values.** `float64(3)`, `int(3)` and
  `json.Number("3")` are one number and all read as `3`; the string `"3"` is a
  different claim and reads as nothing. `"true"` is not a boolean, and `"admin"`
  is not a one-element list. Whether `"yes"` counts as true, or whether
  `"admin editor"` is one role or two, is a guess — and a guess made here becomes
  an authorization decision your issuer never made. The refusal is visible
  instead: the rule denies, you see the 403 while developing, and the fix goes
  where it belongs (a mapper in the identity provider, or a deliberate conversion
  in the declaration).
- **`Int` refuses what it cannot answer**: a number with a fractional part, and
  one beyond 2^53. An integer that large does not survive a JWT — the token
  carries the digits, and decoding lands them in a `float64` — so ids that big
  should be issued as strings.
- **`StringSlice` returns a fresh slice**, and refuses a list holding anything
  but strings rather than returning the strings that happened to be in it.

`encli auth token --claim-json level=3` mints a local token whose claim has the
type the identity provider would give it, which is what makes a rule like this
testable before one exists.

⚠ **A claim is a fact the issuer asserted, not one your database confirmed.** It
is as current as the credential it arrived on: a caller moved out of an
organisation keeps the old `org` until their token expires or their session ends.
For a rule where that lag matters, read the current value instead of trusting the
claim.

#### One boundary worth knowing

The guarantee above covers a buffered response, which is every response a typed
`Endpoint` can produce today. If streaming ever reaches this adapter, the rule
becomes "`Authorize` must precede the first write", and the guarantee then covers
the first byte of the body — not the status line, which the pipeline sends before
the body and cannot take back.

### 認証の設定

呼び出し元の検証は2種類あり、片方だけでも両方でも使えます。設定値そのものの説明は
[config の README](https://github.com/ensoria/config#認証の設定auth_) にあります。

| 種類 | 想定する呼び出し元 | 何が身元になるか |
|---|---|---|
| **JWT** | 人間の利用者（ブラウザ・モバイル） | トークンの `sub` / `scope` クレーム |
| **API キー** | 他のサーバ（サービス間通信） | キーそのもの |

**`AUTH_SECRET` は利用者ごとの鍵ではありません。** JWT の署名鍵で、アプリケーションに1つです。
利用者が1万人いても鍵は1つで、誰なのかはトークンの中身に入っています。また `hs256` は共有鍵
（鍵を持てばトークンを偽造できる）なので**ローカル開発向け**です。本番は `jwks` を使い、
IdP の公開鍵で検証してください。

> **このテンプレートはトークンを発行しません。** 発行（ログイン）は IdP の仕事です
> （方針とその境界は [Where tokens come from](#where-tokens-come-from) を参照）。
> `Auth` に署名鍵や有効期限の設定が無いのはそのためで、
> **アプリケーション自身にとって `AUTH_SECRET` は検証専用**です。
>
> 開発時にトークンが要るときは `encli auth token` を使ってください。これはアプリケーションの
> 外側にある開発用ツールで、`AUTH_SECRET` で署名した短命のトークンを発行します。
>
> ```sh
> TOKEN=$(encli auth token --sub alice --scope users:read)
> curl -H "Authorization: Bearer $TOKEN" localhost:8080/users/1
> ```
>
> `local` と `test` 環境、かつ `AUTH_MODE=hs256` のときにしか動きません（上書きするフラグは
> ありません）。`jwks` ではアプリケーションは発行元の公開鍵しか持たず署名できないため、
> トークンは発行元から取得します。

テンプレート同梱の `AUTH_SECRET` / `AUTH_API_KEYS` は公開値なので、`local` と `test` 以外の
環境ではそのままだと起動を止めます。ただし**判定するのは実際に使われる値だけ**です。
`AUTH_MODE=jwks` では `AUTH_SECRET` はどこからも読まれないため、値が残っていても止まりません
（`hs256` に戻した時点で再び止まります）。`AUTH_API_KEYS` は `AUTH_MODE` に関係なく読まれるので、
どのモードでも同梱キーは拒否されます。

#### API キーの保管を差し替える（`KeyStore`）

`AUTH_API_KEYS` に並べたキーは、**呼び出し元を識別しません**。既定の実装は「通す / 通さない」
だけを返すので、3社にキーを配ってもログには同じ呼び出し元としか残らず、社ごとに権限を
変えることもできません。

実運用でキーを配るなら [`authkit.KeyStore`](internal/plamo/authkit/verifier.go) を実装して
差し替えます。インターフェースは1メソッドだけです。

```go
type KeyStore interface {
	Lookup(key string) (*Principal, error)
}
```

```go
func (s *dbKeyStore) Lookup(key string) (*authkit.Principal, error) {
	client, err := s.repo.FindByKeyHash(hash(key))
	if err != nil {
		return nil, err
	}
	return &authkit.Principal{
		Subject: client.ID,      // ログに残る「どの取引先か」
		Scheme:  authkit.SchemeAPIKey,
		Scopes:  client.Scopes,  // Endpoint.Security のスコープ判定がそのまま効く
	}, nil
}
```

> **⚠ `Lookup` は毎回、呼び出し元ごとに新しい `Principal` を返してください。**
> 手元のキャッシュや表に入っている `*Principal` を**そのまま返さない**ことが重要です。
>
> 返した `Principal` は `authkit.WithPrincipal` でリクエスト context に載り、
> アプリケーションコードが `PrincipalFrom` で取り出して自由に触れます。
> **そこで `Scopes` に `append` されると、同じキーを使う次のリクエストの権限が広がります。**
> `Scopes` はスライスなので、共有インスタンスを返していると変更がそのまま残ります。
>
> ```go
> // ✗ 表の *Principal をそのまま返している
> func (s *cachedKeyStore) Lookup(key string) (*authkit.Principal, error) {
> 	return s.principals[key], nil // 呼び出し側の変更が次のリクエストに残る
> }
>
> // ⭕️ 毎回組み立て直す（スライス・マップは clone する）
> func (s *cachedKeyStore) Lookup(key string) (*authkit.Principal, error) {
> 	p, ok := s.principals[key]
> 	if !ok {
> 		return nil, errors.New("unknown API key")
> 	}
> 	return &authkit.Principal{
> 		Subject: p.Subject,
> 		Scopes:  slices.Clone(p.Scopes),
> 		Scheme:  p.Scheme,
> 		Claims:  maps.Clone(p.Claims),
> 	}, nil
> }
> ```
>
> 上の `dbKeyStore` の例のように**毎回 DB から読んで組み立てる実装なら自然に満たせます**。
> 注意が要るのは、キーの表をメモリに持つ実装（キャッシュ、起動時ロード）です。
> [`plamo/stub` の `APIKeyStore`](internal/plamo/stub/apikey.go) はまさにそれなので、
> 構築時と `Lookup` の両方で `Principal` をコピーしています。
>
> なお `authkit` 既定の実装（`AUTH_API_KEYS` を使うもの）も毎回新しい `Principal` を作るため、
> この問題は起きません。

差し替えは [internal/app/auth/auth.go](internal/app/auth/auth.go) の1行です。

```go
// 既定（開発用のスタブ。local / test 以外では nil = 設定のキー）
keys, err := devKeyStore(*envVal, params.Auth)
if err != nil {
	return nil, err
}
return authkit.NewVerifier(params.Auth, keys)

// 差し替え後
return authkit.NewVerifier(params.Auth, apikey.NewDBKeyStore(repo))
```

#### 開発用のスタブ `KeyStore`

上の `KeyStore` は DB を用意しないと書けませんが、**ローカルでは
[`plamo/stub`](internal/plamo/stub/apikey.go) のスタブが既定で入っています**。
固定の表から呼び出し元を返すだけの実装で、DB も外部サービスも要りません。

**`local` と `test` 以外では構築できません**（コンストラクタがエラーを返します）。
キーがソースや設定に書かれている以上、それ以外の環境では何も守れないためです。
「`stub` という名前だから本番では使わないだろう」は期待であって保証ではないので、
仕組みで閉じています。

配られるキーは2つです。

| キー | `sub` | スコープ | 出どころ |
|---|---|---|---|
| `AUTH_API_KEYS` に並べたキー（同梱キーを含む） | `local-dev` | `orders:read` `orders:write` `users:read` `users:write` `announcements:write` `worker.jobs:read` `worker.jobs:write` `scheduler.tasks:read` `scheduler.tasks:write` | 設定。**ローカルでキーを足せばそのまま使えます** |
| `ensoria-local-development-payment-provider-key` | `payment-provider` | `orders:write` **のみ** | スタブの中だけ。設定には**入っていません** |

2つ目は `POST /order/payment-callback` のためにあります。このエンドポイントは
`Schemes: [apiKey]` と `Scopes: [orders:write]` を宣言していますが、**プロジェクトの
API キーが何でもできてしまうと、この宣言の意味が確かめられません**。権限を絞ったキーが
1つあることで、「認証は通るが権限が足りない」を実際に観測できます。

```sh
# 決済事業者のキー → 通る
curl -i -X POST localhost:8080/order/payment-callback \
  -H "X-API-Key: ensoria-local-development-payment-provider-key" \
  -H "Content-Type: application/json" \
  -d '{"paymentId":"pay_1","orderId":1,"status":"settled"}'
# HTTP/1.1 204 No Content

# 同じキーで GET /order → 403（orders:read を持たない）
curl -i localhost:8080/order \
  -H "X-API-Key: ensoria-local-development-payment-provider-key"
# HTTP/1.1 403 Forbidden

# 知らないキー → 401
curl -i -X POST localhost:8080/order/payment-callback \
  -H "X-API-Key: nope" -H "Content-Type: application/json" -d '{}'
# HTTP/1.1 401 Unauthorized
```

> **なぜ設定のキーだけでは 403 になるのか。** `AUTH_API_KEYS` に並べたキーは
> **スコープを持てません**（`authkit` の既定の実装は「通す / 通さない」だけを返します）。
> そのため `Scopes` を宣言したエンドポイントは、認証が通ったあとに 403 を返します。
> スタブはここを埋めるためのもので、**本番で同じことをするのが上の `KeyStore` 実装**です。

スタブが入るのは、次のすべてを満たすときだけです。それ以外では `nil` が渡り、
**このスタブが存在しなかったときとまったく同じ動作**になります。

- `local` または `test` 環境である
- `AUTH_API_KEYS` に1つ以上キーがある（API キーを使わない設定を、ここで勝手に有効化しない）
- `AUTH_API_KEYS_EXTERNAL` が立っていない（自前の `KeyStore` を隠さない）

**設定は次のようにします。**

| 環境変数 | 値 | 理由 |
|---|---|---|
| `AUTH_API_KEYS_EXTERNAL` | `true` | **必須。** 立てないと起動時に停止します（後述） |
| `AUTH_API_KEYS` | **空のまま** | 差し替えた時点で無視されます。値を残すと「このキーで入れる」という誤解を招きます |
| `AUTH_API_KEY_HEADER` | 既定のままで可 | ヘッダ名は差し替え後も設定から読まれます |

`AUTH_API_KEYS_EXTERNAL` が必要なのは、**設定しか読めない処理があるため**です。実行中の
アプリケーションは検証器に「何を検証できるか」を直接聞けますが、ドキュメント生成
（`encli generate ...`）は DB に繋がずに設定だけを読みます。この宣言が無いと、設定にキーが
1つも無いことから「API キーは使えない」と判断され、生成される OpenAPI から
`securitySchemes` の API キーが消えます。

実装するときの注意点です。

- **キーは平文で保存しない。** ハッシュで保存し、照合もハッシュで行います
- **`Lookup` は毎リクエスト呼ばれます。** DB に毎回問い合わせると負荷になるので短時間の
  キャッシュを検討してください。ただしキャッシュ時間がそのまま失効の反映遅延になります
- **エラーの中身は外に漏れません。** アダプタが 401 に丸め、本文は理由を明かしません。
  `Lookup` のエラーに内部情報を書いてもクライアントには出ません（ログには出ます）

#### Cookie authentication (browser sessions)

A browser needs a credential it can hold between requests, and neither of the two
above will do: a JWT put where JavaScript can read it is readable by anything
injected into the page, and an API key is a machine's credential. What a browser
gets instead is an opaque id in an `HttpOnly` cookie, matched against a record on
the server.

Naming a store turns it on. There is no separate enable switch, because two keys
expressing one fact can disagree:

```sh
AUTH_SESSION_STORE=redis   # redis, or memory (local and test only)
```

The browser presents its token **once**, and is served by cookie from then on.
Because the record lives on the server, signing out takes effect on the next
request rather than whenever the token would have expired.

##### The two routes the framework serves

| Route | Accepts | Answers |
|---|---|---|
| `POST /session` | `Schemes: [jwt]` — a bearer token | `201` + `Set-Cookie` |
| `DELETE /session` | `Schemes: [session]` — the cookie | `204` + the instruction to drop it |

**`/session` is where this framework puts the session exchange, and a project
should treat both methods on that path as taken.** They are registered by
[internal/app/auth/api](internal/app/auth/api/module.go), which
[internal/app/bootstrap/server](internal/app/bootstrap/server/server.go) imports
for its `init()`. If you declare a module of your own on `/session`, both are
registered on the same path and the collision is yours to discover at runtime.

> `DELETE /session` answers `401`, not `204`, when there is no live session —
> `Schemes: [session]` means a verified caller is required, and a request with no
> cookie has none. **The response still carries the instruction to drop the
> cookie**, so both answers leave the caller signed out; a client can treat them
> identically. Signing out twice therefore produces one `204` and one `401`.

##### Trying it

Both routes are ordinary HTTP, so the whole exchange fits in `curl`. The first
line stands in for the identity provider; with a real one the token comes from
there instead (see [Developing against Keycloak](#developing-against-keycloak)).

```sh
# 1. a token, the way an identity provider would hand one over
TOKEN=$(encli auth token --sub alice --scope users:read)

# 2. trade it for a session
curl -i -X POST localhost:8080/session \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"persistent":false}'

# HTTP/1.1 201 Created
# Set-Cookie: __Host-session=MTIdMx4suWOEK-ur...; Path=/; HttpOnly; Secure; SameSite=Lax
# {"subject":"alice","persistent":false,"expires_at":"2026-09-07T13:56:09Z"}

# 3. from here on the cookie is the whole credential — no token, no header
curl -s -o /dev/null -w '%{http_code}\n' localhost:8080/users/1 \
  -H 'Cookie: __Host-session=MTIdMx4suWOEK-ur...'
# 200

# 4. sign out. The session stops working immediately and everywhere
curl -i -X DELETE localhost:8080/session -H 'Cookie: __Host-session=MTIdMx4suWOEK-ur...'
# HTTP/1.1 204 No Content
```

`{"persistent":true}` in step 2 is the "keep me signed in" box: it puts the
session on the longer of the two lifetimes
(`AUTH_SESSION_PERSISTENT_ABSOLUTE_TTL` rather than `AUTH_SESSION_ABSOLUTE_TTL`).
Nothing else about the exchange changes.

> ⚠ **A browser on plain `http://` will not send this cookie back.** It is issued
> `Secure`, which `curl` ignores and a browser does not. To develop a frontend
> over plain HTTP, set **both** of these — the first alone is refused at startup,
> because a browser silently discards a `__Host-` cookie that is not `Secure` and
> every sign-in would appear to succeed and then not have happened:
>
> ```sh
> AUTH_SESSION_COOKIE_INSECURE=true   # local and test only
> AUTH_SESSION_COOKIE_NAME=session    # the __Host- prefix requires Secure
> ```

##### Changing the path

`/session` is **not reserved by machinery**. Nothing in the framework routes,
dispatches or looks up by that literal — it is a declared route like any other,
written once:

```go
// internal/app/auth/api/module.go
const SessionPath = "/session"
```

Change that constant and the endpoints move. The generated documentation follows
on its own: the `session` security scheme's description quotes `SessionPath`
rather than a copy of it, so `securitySchemes` keeps naming the path you actually
serve.

**Prefer not to, though.** Every example in this README, the identity-provider
setup, and anything `encli` adds later assume `/session`, so a project that moves
it diverges from its own framework's documentation for as long as it lives.
Change it when `/session` collides with a resource you own — a `Session` model of
your own, say — and not for taste.

##### Turning cookie authentication off

An application whose callers are all services or mobile clients turns it off in
**two places, and both are required**:

1. unset `AUTH_SESSION_STORE`
2. remove the blank import of `internal/app/auth/api` from
   [internal/app/bootstrap/server](internal/app/bootstrap/server/server.go) —
   **and from [internal/app/bootstrap/describe/doc.go](internal/app/bootstrap/describe/doc.go)**,
   or the generated documents keep describing two endpoints you no longer serve

Neither does it alone, and the combinations are not symmetric:

| `AUTH_SESSION_STORE` | Blank import | Result |
|---|---|---|
| set | kept | Cookie authentication, the normal setup |
| set | removed | Boots. Session cookies are still **verified**; nothing can **create** one. Useful when another service issues them |
| unset | kept | **Refused at startup.** The endpoints would answer `503` to every sign-in |
| unset | removed | Cookie authentication off |

**Leave the two `session.*` constructors in the dependency graph either way.**
They answer `nil` when `AUTH_SESSION_STORE` is unset, which is exactly what "off"
looks like:

```go
session.NewSessionStore(envVal),   // required: NewVerifier takes a sessionkit.Store
session.NewSessionCookies,         // may be removed once the blank import is gone
```

Deleting `NewSessionStore` does not turn anything off — it fails the graph with
`missing type: sessionkit.Store`, because the verifier asks for one whether or
not sessions are configured.

##### Where the sessions are kept

`AUTH_SESSION_STORE` picks the store, and the choice is about what a restart
does:

| Value | Records live | Use |
|---|---|---|
| `redis` | In Redis, on database `AUTH_SESSION_REDIS_DB` (default `4`) | Everywhere. The only option outside local/test |
| `memory` | In the process | Local and test only — **refused at startup elsewhere**, with the reason |

`memory` loses every session when the process stops, and two processes do not
share one. That is fine for a single `go run` and wrong for anything else, which
is why naming it outside local/test is a startup failure rather than a surprise
during a rolling deploy.

The Redis keys are namespaced so that a person looking at the database can tell
what they are reading:

```
auth:session:<id>       one session record
auth:revoked:<subject>  the marker RevokeSubject leaves
auth:apikey:<fingerprint>   API keys, when AUTH_KEYSTORE=redis (database 3)
```

**Give sessions a database of their own.** The default already does
(`AUTH_SESSION_REDIS_DB=4`, with API keys on `3` and the ordinary read cache
elsewhere), and the reason is blunt: a `FLUSHDB` aimed at a cache is a routine
thing to do, and on a shared database it signs out every user at once. Session
records also expire on their own — every one is written with a TTL — so a store
that grows without bound means something else is wrong, not that a cleanup job is
missing.

##### What a cookie forces you to configure

A cookie is attached by the browser to **every** request to this origin, whoever
caused it — including a form on another site. That is the one weakness cookies
have and bearer tokens do not, and it is why two settings stop being optional:

- **`CORS_ALLOW_ORIGIN` may not include `*`**, alone or beside other origins
  (`https://app.example.com, *` claims every site just as `*` does). A wildcard
  says every site is this application's frontend, and the WebSocket upgrade
  would then accept a handshake from any of them with the cookie attached. The
  application refuses to start with that combination, and browsers refuse `*`
  together with credentials for ordinary requests in any case. A frontend served
  from this same origin needs no CORS at all — leave the key unset.
- **`CORS_ALLOW_CREDENTIALS=true`** when the frontend is on another origin, or the
  browser drops the cookie and every request arrives anonymous.

The same list feeds the cross-origin check in
[internal/middleware/csrf.go](internal/middleware/csrf.go), which refuses
state-changing requests a browser reports as coming from an untrusted origin.
It reads `CORS_ALLOW_ORIGIN` rather than a setting of its own, so the two cannot
disagree about which origin is yours. See the next section for how the two
layers divide the work.

#### CORS, and which layer refuses

`CORS_ALLOW_ORIGIN` is read once, by
[`middleware.ParseOrigins`](internal/middleware/origin.go), and handed to
everything that has to know which other origin is your frontend. Three things
do, and they must not answer differently:

| | Reads it for |
|---|---|
| [`middleware.CORS`](internal/middleware/cors.go) | telling the browser whether it may read the response |
| [`middleware.CSRF`](internal/middleware/csrf.go) | refusing state-changing requests from elsewhere |
| the WebSocket upgrade | an upgrade is a `GET`, which the cross-origin check always allows |

**For ordinary requests only one of them refuses anything, and it is not
CORS.** (The WebSocket upgrade refuses too; see
[Which sites may open a connection](#which-sites-may-open-a-connection).) CORS is enforced by
the *browser*: the headers are an instruction, and a caller that is not a browser
ignores them — including a script that simply omits `Origin`. So a server-side
CORS refusal would stop honest cross-origin frontends while stopping nothing that
meant harm. The cross-origin check refuses instead, and only the requests worth
refusing: the ones that change state. One refusal, one error shape:

```json
{"error":{"code":"cross_origin_denied","message":"this request did not come from an allowed origin"}}
```

The settings:

| | |
|---|---|
| `CORS_ALLOW_ORIGIN` | Comma-separated. **Unset is the same-origin deployment** — nothing cross-origin is meant to work, and the middleware leaves every response untouched. Each origin is written exactly as a browser sends it in `Origin`; see below |
| `CORS_ALLOW_CREDENTIALS` | Required for cookies (or `Authorization`) to cross origins. Never sent alongside `*`, which browsers refuse |
| `CORS_ALLOW_METHODS`, `CORS_ALLOW_HEADERS`, `CORS_MAX_AGE` | Preflight only — they answer "what *would* be permitted" |
| `CORS_EXPOSE_HEADERS` | Which response headers the page may read |

Two details that are easy to get wrong, and that a server-side test does not
catch — both are pinned by specs in
[cors_test.go](internal/middleware/cors_test.go):

- **The headers go on the real response, not only on the preflight.** With them
  on the preflight alone the browser sends the request, the server serves it, and
  the browser then blocks the response — a `200` in your log and a network error
  in the console.
- **`Access-Control-Allow-Origin` carries one origin, never the configured
  list.** With two origins allowed, each request is answered with the one that
  matched, and `Vary: Origin` is sent so a cache cannot replay one origin's
  answer to another.

**Write each origin exactly as a browser sends it** in the `Origin` header:
`scheme://host`, lowercase, with a port only when it is not the scheme's
default, and nothing after the host — `https://app.example.com`. CORS, the
cross-origin check and the WebSocket upgrade all compare the header with it
exactly, so `https://App.example.com`, `https://app.example.com:443` or
`https://app.example.com/` would never match, and the frontend would be refused
by all three with nothing said. The application refuses to start instead,
naming each such value and how to write it. `null` and patterns such as
`https://*.example.com` are refused the same way: `null` is sent by sandboxed
iframes and `data:` URLs, which any page can create, and the comparison is
exact, so a pattern matches nothing.

> **CORS is not access control.** It decides what a *page in a browser* may read,
> and nothing else — every non-browser caller ignores it. What may be called, and
> by whom, is `Endpoint.Security` and the credential the caller presents.


### Where tokens come from

This application verifies credentials. It does not issue them: there is no user
store here, nothing that hashes a password, and nothing that signs a token for a
person. Signing in happens at an identity provider, and what reaches this
backend is the result of it.

That is a decision, not a gap in the template:

- **It removes the worst migration there is.** Adding an identity provider later
  means moving user records, re-hashing passwords into a format the new system
  accepts, and making every client sign in again on the same day. A project that
  started at an identity provider never has that week.
- **An application that stores no passwords cannot leak them.** The whole class
  of incident — a credential dump — needs credentials to dump.
- **A door that exists gets used.** "Supported but discouraged" self-issuance is
  what a project reaches for the week before a deadline, and what nobody revisits
  afterwards. There is no such door here, deliberately: not even a disabled one.

So the story is one sentence: **the application verifies, the identity provider
issues.**

#### Three things that look like exceptions and are not

| What | Why it is inside the policy |
|---|---|
| **API keys** (`X-API-Key` and `KeyStore`) | A machine's credential, for callers that cannot speak OAuth — a payment provider's callback, a partner's batch job. It identifies a service, never a person, and no human identity is issued anywhere in the flow. |
| **`encli auth token`** | It runs in `local` and `test` only, and only under `AUTH_MODE=hs256`, with no flag that overrides either check. Every deployed environment uses `jwks`, where this application holds the issuer's public keys and can sign nothing at all. It is how you call your own endpoints before an identity provider exists. |
| **Browser sessions** | A session is traded for a token that was verified first (`POST /session`). It says who the identity provider already said you are, and unlike a token it can be taken back. See [Cookie authentication](#cookie-authentication-browser-sessions). |

One thing is genuinely absent: **refresh tokens**. This backend does not issue,
store, rotate, receive or verify them — that is the identity provider's token
endpoint, and reimplementing rotation and reuse detection here would be
reimplementing the part that is easiest to get subtly wrong. A browser holds a
session instead; a native app refreshes directly with the identity provider and
presents the fresh token here like any other.

#### If you would rather not depend on someone else's service

Run an identity provider yourself. The answer to "we cannot use a third-party
SaaS" is a proven product on your own infrastructure — Keycloak, Authentik,
Zitadel — rather than a login endpoint of your own. Password reset, email
verification, lockout, MFA, social login, account linking and admin tooling are
finished problems there, and unfinished ones in anything written this quarter.

Nothing changes on this side. A self-hosted issuer is configured exactly like a
hosted one:

```sh
AUTH_MODE=jwks
AUTH_JWKS_URL=https://sso.example.com/realms/acme/protocol/openid-connect/certs
AUTH_ISSUER=https://sso.example.com/realms/acme
AUTH_AUDIENCE=acme-api
```

The next section runs exactly that arrangement against a Keycloak this
repository already carries, so the configuration above can be tried before any
infrastructure exists. Its realm is a development realm and not a starting point
for a production one — [.keycloak/README.md](.keycloak/README.md) says what is
in it and why.

##### Before it carries production traffic

Running an identity provider is its own operational job, and its documentation
is the place to learn it. What the compose service here leaves out, in the order
it tends to hurt:

- **A database of its own**, backed up and restorable. It holds your users; it is
  a system of record, not a cache.
- **More than one instance**, behind whatever fronts your services.
- **A fixed public hostname and TLS.** The issuer URL is written into every token
  and checked on every request, so it cannot be whatever hostname a request
  happened to use.
- **An admin console that is not on the public internet**, with administrator
  accounts that use MFA.
- **An upgrade plan.** Realms migrate between versions, and a login system that
  cannot be upgraded becomes one that cannot be patched.
- **Signing-key rotation.** Verification here follows it by itself — the key set
  is refetched on the interval `AUTH_JWKS_CACHE_TTL` sets — but rotating in the
  first place is the issuer's side to arrange.

Keycloak's [server guide](https://www.keycloak.org/guides) covers each of these.


### Developing against Keycloak

`AUTH_MODE=hs256` with `encli auth token` is enough for almost all local work,
and it is what the template ships with. What it cannot show is the arrangement
every deployed environment actually uses — `AUTH_MODE=jwks`, where the
application holds only the issuer's **public** keys and can sign nothing.

That difference is not cosmetic. Under `jwks` the application fetches and caches
a key set, checks `iss` and `aud`, and gets its `sub` and its scopes from
somebody else's decisions. A browser sign-in becomes a redirect to a login page
rather than a command you ran. Each of those is a way to be misconfigured, and
none of them exists under `hs256` — so the first time they are exercised should
not be in an environment where it matters.

`compose.yaml` carries a Keycloak for exactly that, behind a profile so it does
not start with everything else:

```sh
docker compose --profile keycloak up -d
```

It imports [.keycloak/ensoria-realm.json](.keycloak/ensoria-realm.json) on first
start: a realm named `ensoria`, a public client `ensoria-frontend`, a user
`alice` / `alice`, and one client scope per permission the template's endpoints
and WebSocket messages declare. [.keycloak/README.md](.keycloak/README.md) explains what is in it and
why — including two mappers without which Keycloak's defaults produce a token
this application refuses.

#### Pointing the application at it

Comment out `AUTH_MODE=hs256` and `AUTH_SECRET` in
[internal/config/.env](internal/config/.env) — a project is in one mode or the
other, not both — and add:

```sh
AUTH_MODE=jwks
AUTH_JWKS_URL=http://localhost:8081/realms/ensoria/protocol/openid-connect/certs
AUTH_ISSUER=http://localhost:8081/realms/ensoria
AUTH_AUDIENCE=ensoria
```

`AUTH_ISSUER` and `AUTH_AUDIENCE` are optional in general and worth setting here,
because leaving them out is what a mistake looks like: without `aud`, any token
the issuer signed is accepted, including one minted for a different application
in the same realm.

`encli auth token` stops working at this point, and says so rather than issuing
something that would be refused — under `jwks` the application has nothing to
sign with. Tokens come from Keycloak instead:

```sh
TOKEN=$(curl -s -X POST \
  http://localhost:8081/realms/ensoria/protocol/openid-connect/token \
  -d grant_type=password -d client_id=ensoria-frontend \
  -d username=alice -d password=alice \
  -d scope="users:read users:write orders:read orders:write" \
  | jq -r .access_token)
```

`scope` is the part worth noticing: the permissions are **optional** client
scopes, so a caller asks for them and gets a token carrying only those. Asking
for none is how you see a `403` from an endpoint that declares
`Scopes: []string{"users:read"}` — the same demonstration the API key section
makes with a key that lacks a scope.

From here everything is as it was. The token is a bearer token:

```sh
curl -H "Authorization: Bearer $TOKEN" localhost:8080/users/1          # 200
curl -X POST localhost:8080/session -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{"persistent":false}'        # 201 + Set-Cookie
```

The `subject` in that response is now Keycloak's user id rather than a name you
chose, which is what a real deployment records as the session's owner.

#### The four things that usually go wrong

- **`iss` does not match.** The token says one thing and `AUTH_ISSUER` another,
  usually because Keycloak decided its own hostname from the request. The compose
  service sets `KC_HOSTNAME` so it cannot — if you run Keycloak some other way,
  set it there too.
- **`aud` is `account`.** Keycloak's default audience is not the application, so
  every token is refused. The realm adds `ensoria` with an audience mapper.
- **A claim that should be a number arrives as a string.** Keycloak's attribute
  mappers write strings unless `jsonType.label` says otherwise, and a rule
  reading a number refuses a string rather than guessing (see
  `POST /order/{id}/approval`). The realm's `approval-limit` mapper shows the
  setting.
- **Scopes arrive but nothing is authorized.** The application reads permissions
  from the space-separated `scope` claim (RFC 8693). Keycloak can also be
  configured to put roles in `realm_access.roles`, or into `scope` as a JSON
  array — neither is read, and both fail silently, leaving a token that
  authenticates and authorizes nothing.

#### Turning it off again

Restore `AUTH_MODE=hs256` and `AUTH_SECRET`, and stop the container:

```sh
docker compose --profile keycloak down ensoria-ensoria-template-keycloak     # keep the realm
docker compose --profile keycloak down -v ensoria-ensoria-template-keycloak  # drop it, so the JSON is imported again
```

⚠ Name the service. Without it, `down` stops every container in the project,
and `-v` deletes every named volume in it — the databases', the object store's
and the broker's included — not only the realm.


### 検証は宣言するだけ

`BodyRules` / `PathRules` / `QueryRules` に宣言した検証は、`Handle` が呼ばれる**前**に実行されます。
違反した場合はアダプタが 422 とフィールド単位のエラーを返すので、`Handle` の中で
ステータスやメッセージを組み立てる必要はありません。

各フィールドの詳細（必須・任意・条件付き必須の別を含む）は
[endpoint.go](internal/plamo/restkit/endpoint.go) の doc コメントに書いてあります。

### リクエストのフィールドを必須にする

JSON では**キーが無いことと、ゼロ値が入っていることを区別できません**。`{"count": 0}` と
`{}` は、どちらも Go の `int` フィールドでは `0` になります。そのため必須の宣言方法は
フィールドの型によって変わります。

| フィールドの型 | 必須の宣言 | 判定 |
|---|---|---|
| `string` | `vkit.Required()` | 空文字列を「未指定」とみなす |
| `[]T` | `vkit.SliceNotEmpty()` | 空スライスを「未指定」とみなす |
| **ポインタ（型は問わない）** | `vkit.NotNil()` | **キーの有無だけを見る。ゼロ値でも通る** |
| 非ポインタの数値 | `vkit.NumNotZero()` | 0 を「未指定」とみなす（後述の制限あり） |

「0 や空文字列を正当な値として受け取りたいが、指定は必須」という場合は、
**フィールドをポインタにして `NotNil()`** を使ってください。これが唯一、
「指定しなかった」と「ゼロ値を指定した」を区別できる形です。

```go
// dto
type PaymentCallback struct {
	OrderId *int `json:"orderId"`
}

// エンドポイント
BodyRules: []*rule.RuleSet{
	{Field: "orderId", Rules: []rule.Rule{vkit.NotNil(), vkit.MinValue(1)}},
},

// Handle の中
id := *req.OrderId
```

> ⚠️ **`NotNil()` は非ポインタのフィールドでは何も強制しません。** 非ポインタには常に値が
> あるため、必ず成功します。ドキュメントには「必須」と出るのに実際には素通りする、という
> 食い違いが起きるので、`NotNil()` を書いたらフィールドがポインタか確認してください。

> **`NumNotZero()` は妥協手段です。** 0 を「未指定」と同義に扱うので、0 が正当な値である
> フィールド（件数・残高・座標など）には使えません。既存の DTO をポインタに変えたくない
> 場合の逃げ道として用意しています。

**制約と必須は別の宣言です。** `MinValue(1)` のような制約は「値があるとき、それがどうで
あるべきか」だけを述べます。値が無ければ検証されずに通るので、「任意だが、指定されたら
1 以上」がそのまま書けます。必須にしたい場合は上記の必須ルールを併記してください。

### 部分更新（PATCH）: `optional.Optional[T]`

部分更新では、**「そのフィールドに触れない」と「そのフィールドを空にする」を区別する**
必要があります。JSON では `{}` と `{"nickname": null}` の差ですが、ポインタでは
どちらも `nil` になって表せません。

`optional.Optional[T]` はこの3状態を保持します。

```go
type UpdateUser struct {
	Name     optional.Optional[string] `json:"name"`
	Nickname optional.Optional[string] `json:"nickname"`
}
```

| リクエスト | `IsSet()` | `Get()` | 意味 |
|---|---|---|---|
| `{}` | `false` | `_, false` | 触れない |
| `{"nickname": null}` | `true` | `_, false` | 空にする |
| `{"nickname": "taro"}` | `true` | `"taro", true` | その値にする |

`Handle` では **`IsSet()` を見ないと、送られなかったフィールドをゼロ値で上書きします**。

```go
if name, ok := req.Name.Get(); ok {
	user.Name = name          // 値が送られてきた場合だけ反映する
}
if req.Nickname.IsSet() {
	// 送られてきた。値があれば設定、null なら削除
}
```

フィールドごとに許す操作は宣言で変えられます。

```go
BodyRules: []*rule.RuleSet{
	// 省略はできるが、送るなら値が要る（null で消すことは許さない）
	{Field: "name", Rules: []rule.Rule{vkit.NotNullIfSet(), vkit.MaxLength(10)}},
	// nickname は宣言なし = 省略も null も値も許す
},
```

生成ドキュメントには、`Required` 列（省略できるか）と `Nullable` 列（null にできるか）
の組み合わせとして出ます。OpenAPI では `type: ["string", "null"]` と `required` の
有無で同じことを表現します。

> **`Optional[T]` は部分更新のための型です。** 通常の作成・更新（POST / PUT）では
> 「未指定」と「null」を区別する理由が無いので、ポインタ + `NotNil()` で十分です。
> 区別が要らない場所で使うと、`Handle` の分岐が無駄に増えます。


## WebSocket channels

A WebSocket channel is an entry point from outside, exactly as an HTTP endpoint
is, and it is held to the same rules. A connection is authenticated with the
credentials HTTP accepts: a browser's session cookie, a machine's bearer token
or API key. A channel that declares nothing is closed, and opening one has to be
written down. What a channel adds is time: a request is over in milliseconds,
while a connection may stay open for hours — longer than the credential it was
opened with stays valid.

### Who may connect: `Security` on the channel

```go
// Anyone, anonymous callers included.
Security: &wskit.SecuritySpec{Public: true},

// A verified caller holding every scope listed.
Security: &wskit.SecuritySpec{Scopes: []string{"orders:read"}},

// Only callers who connected with a session cookie.
Security: &wskit.SecuritySpec{Schemes: []string{authkit.SchemeSession}},

// Nothing declared: a verified caller, with any credential the application verifies.
```

The fields mean what they mean on `restkit.SecuritySpec`. The declaration is
judged before the upgrade, while the handshake is still an HTTP request, so a
refused caller gets an ordinary HTTP response in the shared error shape and no
connection is ever opened:

| Situation | Answer |
|---|---|
| `Public: true` | upgraded, whoever is calling |
| No verified caller | **401** `unauthenticated` |
| A credential of a kind not in `Schemes` | **403** `forbidden` |
| A scope in `Scopes` missing | **403** `forbidden` |

These checks run before anything the channel adds in `Configure`, in this order:
`upgrade-origin` (did the page come from an origin this application serves?),
`auth-upgrade` (verify the credential), `channel-security` (this declaration),
`caller-watch` (start following the caller — see
[A connection does not outlive its credential](#a-connection-does-not-outlive-its-credential)).

A channel built with `wskit.Raw`, for framing that is not the envelope, takes the
same declaration as its second argument, with the same meaning: `nil` is closed.
"Raw" describes the messages, not the access.

The startup checks are HTTP's as well. A channel — or a message on it, see below
— that needs a caller when nothing is configured to verify one, a channel that
limits itself to a kind of credential the application cannot verify, and one
declaring `Public` together with `Schemes` or `Scopes` all stop the application
from starting.

Whether a caller may join *this* room — `/ws/rooms/{id}` — is not something a
declaration can know. Decide it where the room is known: in a pre-upgrade
middleware added in `Configure`, which answers with an HTTP status before any
connection exists, or in `OnOpen`.

### Which sites may open a connection

The same-origin policy does not apply to WebSocket connections. A page on any
site can open one to this server, the browser attaches the session cookie to the
handshake, and that page can then read everything the connection carries. So
every handshake is checked for where it came from, before its credential is
looked at:

| The handshake's `Origin` | Answer |
|---|---|
| None | accepted: the caller is not a browser, so no cookie was attached on anyone's behalf |
| This same host | accepted, which is what makes a same-origin deployment work with no configuration |
| An origin `CORS_ALLOW_ORIGIN` names, or any origin when it includes `*` | accepted |
| Anything else, an empty `Origin` included | **403** `cross_origin_denied` |

⚠ "This same host" is compared on the host alone, because the request carries no
scheme to compare: a page on `http://example.com` reads as the same origin as
`https://example.com`. HSTS is what closes that, by making the plain-HTTP page
impossible to serve.

The rule is applied twice. The `upgrade-origin` guard applies it first, and
records the refusal as `upgrade_origin_denied_log`. The WebSocket library
applies it again at the upgrade, so a channel stays closed to other sites even
if the guard is lost. Both are given the origins `CORS_ALLOW_ORIGIN` names — the
same ones CORS and the cross-origin check use — so the three cannot disagree
about which site is your frontend.

That is why a channel cannot set an origin rule of its own. A channel that sets
`Upgrader.Origin`, or `Upgrader.FailureResponse` (how a refused handshake is
answered), in `Configure` or on the module it gives `wskit.Raw` stops the
application from starting. The rest of the `Upgrader` is the channel's to set.
To admit *fewer* origins on one channel than the application does, refuse the
others in a pre-upgrade middleware of the channel.

### Every way a handshake is refused

A refused handshake is an ordinary HTTP response in the shared error shape,
whichever check refused it — the guards in front of the channel, or the
WebSocket library itself:

```json
{"error":{"code":"invalid_handshake","message":"this endpoint accepts only a WebSocket handshake"}}
```

| Situation | Answer |
|---|---|
| An origin this deployment does not trust | **403** `cross_origin_denied` |
| No verified caller, on a channel that is not public | **401** `unauthenticated` |
| A credential of a kind not in `Schemes`, or a scope in `Scopes` missing | **403** `forbidden` |
| The store behind the credential could not be reached | **503** `unavailable` |
| The server is shutting down | **503** `unavailable` |
| Not a WebSocket handshake: the `Upgrade`, `Connection`, `Sec-WebSocket-Key` or `Sec-WebSocket-Version` header missing or wrong | **400** `invalid_handshake` |
| A handshake sent with a method other than `GET` | **405** `invalid_handshake`, with `Allow: GET` |
| A failure on this side | **500** `internal_error` |

A 503 is worth retrying later; nothing about the caller's credential was
decided. The generated AsyncAPI document says the same in its WebSocket
conventions.

### Conditions on one message

A channel can be open to everyone and still keep some of its messages for some
callers. A received message says so on its `ReceiveOpts`:

```go
// Anyone connected may echo: no Security.
wskit.Receive[dto.UserEcho](EchoMessage, wskit.ReceiveOpts{ /* ... */ }, c.handleEcho),

// Only a signed-in caller may ask who they are.
wskit.Receive[dto.UserWhoAmI](WhoAmIMessage, wskit.ReceiveOpts{
	Security: &wskit.MessageSecurity{},
}, c.handleWhoAmI),

// Only a caller holding announcements:write may announce.
wskit.Receive[dto.UserAnnounce](AnnounceMessage, wskit.ReceiveOpts{
	Security: &wskit.MessageSecurity{Scopes: []string{"announcements:write"}},
}, c.handleAnnounce),
```

⚠ **`nil` means the opposite of what it means on the channel.** On a channel,
`nil` is closed. On a message, `nil` adds nothing: the message asks only what the
channel asked. A message's declaration can only add to the channel's conditions
— a connection exists only because it met them, so there is nothing left to
relax. Any non-nil value requires a verified caller, and `Scopes` add to that.

A refused message is answered with the error message, and the connection stays
open:

```json
{"type": "error", "data": {"code": "forbidden", "message": "this operation is not allowed for the caller", "message_type": "user.announce"}}
```

`unauthenticated` (nobody is signed in on this connection) and `forbidden` (a
scope is missing) mean what 401 and 403 mean. The message is judged before its
payload is decoded, so a caller who may not send it learns nothing about what
its payload has to look like. Scopes are judged through the
[implication table](#the-implication-table), so `admin` may announce although
nothing in the channel mentions `admin`.

There is no `Security` on `SendOpts`, on purpose. Nothing judges who a sent
message reaches (see [Broadcasting, and who it reaches](#broadcasting-and-who-it-reaches)),
and a field there would read as a promise that something did.

### A connection does not outlive its credential

The caller is verified once, at the handshake. From then on, the connection is
followed for as long as it is open:

| The connection was opened with | What ends it |
|---|---|
| a bearer token (JWT) | the token's `exp`, on time. Nothing can end a token earlier, so nobody is asked |
| a session cookie | the session being signed out, ended or expired — found by asking the session store again |
| an API key | the key being removed — found by asking the key store again |
| nothing (a public channel) | nothing: there is no credential to follow |

Sessions and keys are asked about again every `AUTH_WS_RECHECK_INTERVAL`
(default `5m`; under `1s` is refused as a mistyped unit). That interval is the
longest a connection outlives a signed-out session or a removed key, and
shorter means more lookups. Each wait is shortened by a random amount of up to a
fifth, so that connections opened together — right after a deploy — do not all
ask at once. A recheck also extends the session's idle limit: a tab with a live
connection is a tab in use.

| A recheck finds | What happens |
|---|---|
| The credential still holds | The connection's caller is replaced by the one just found, scopes included, and every handler sees it from the next message on — `authkit.PrincipalFrom`, `initiator.From` and a message's declaration alike. If that caller no longer meets the channel's declaration, the connection is closed with **4403** |
| The session or the key is gone | Closed with **4401** |
| The store did not answer | **Nothing is closed.** A warning is logged (`ws_recheck_unavailable_log`), and the next recheck asks again |

The last row is deliberate. An outage says nothing about anybody's credential,
and closing every connection because a store blinked would turn a store outage
into an outage of every channel. A single question to the store is cut off after
10 seconds, so a store that hangs delays the next recheck instead of stopping
them.

Which row of the first table applies is decided by the kind of credential the
connection was opened with, never by the caller's claims. A session keeps the
claims of the token it was traded for, `exp` included, and that `exp` is not the
session's.

#### What a client should do with 4401 and 4403

The two codes are HTTP's 401 and 403, moved into the range WebSocket leaves to
applications, and they ask a client for opposite things:

| Close code | Meaning | The client should |
|---|---|---|
| **4401** | The credential the connection was opened with is no longer valid: a token expired, a session was signed out or ended, a key was removed | authenticate again — refresh the token, or send the user to sign in — and **then** reconnect |
| **4403** | The caller is still who they were, but no longer meets the channel's conditions: a scope it requires was taken away | **not** reconnect on its own: the handshake is refused with a 403 until the caller's permissions change |

A client that reconnects on every close without looking at the code retries,
on 4401, with the credential that just stopped working, and on 4403 into a 403
for ever. Reconnecting with a backoff is still right for a connection that was
dropped (1006) or a server that went away (1001).

The generated AsyncAPI document states both codes with these meanings
(`x-conventions.websocket.recheck`), so a client team can find them without this
page. Each closure is also recorded, at INFO: `ws_credential_invalid_log` for
4401, `ws_connection_forbidden_log` for 4403.

### Broadcasting, and who it reaches

```go
err := Announcement.Broadcast(ctx, event.Session.Connections(), msg)
```

A broadcast reaches **every connection on the same path, on this instance**: the
full path, path parameters included (`/ws/rooms/1` and `/ws/rooms/2` are separate
groups), and only the connections this process holds. Nothing judges, connection
by connection, who may receive what.

That is safe for what it is. Every connection on a path met the channel's
declaration when it connected and goes on meeting it, or the recheck closes it:
access is decided when a client joins, which is the usual model for real-time
channels. What it does not give you, today:

- **No way to send to a connection from outside its handlers** — from an HTTP
  request, a broker message or a job.
- **No addressing by user or group, and no delivery across instances.** Two
  instances behind a load balancer each broadcast to their own connections only.

Until there is:

- **Never broadcast what only some recipients may see and let the client discard
  the rest.** Every connection on the path receives it, and anyone can read it in
  their browser's developer tools.
- Answer the caller who asked on their own connection only, with the sender's
  `Send(ctx, event.Conn, msg)` rather than `Broadcast`.
- Make rooms out of paths — `/ws/rooms/{id}`, with a check on joining that room —
  so that a broadcast reaches only those who were let in.


## Who started the work: `Initiator`

Work often travels further than the request that started it: an HTTP request
publishes a message, a consumer enqueues a job, a scheduled task fans out.
`initiator.From(ctx)` answers *whose action started this* the same way on every
one of those paths:

```go
from := initiator.From(ctx)
from.Kind()   // initiator.KindAppUser, initiator.KindAPIKey, initiator.KindSystem, ...
from.ID()     // who, within that kind; "" when nobody is known
from.Claims() // the claims this application carries, or nil
```

It always answers. Not knowing is an answer too: `initiator.KindUnknown`.

### Authorize with the Principal; ask the Initiator who did it

The two look alike and are not interchangeable:

| | `authkit.Principal` | `initiator.Initiator` |
|---|---|---|
| What it is | the caller *this process verified* | who started the work, as it was handed along |
| Where it exists | only at an entry point (HTTP, WebSocket) | everywhere: entry points, consumers, jobs, scheduled tasks |
| Scopes | yes | **no** |
| Use it to | authorize | record, audit, attribute — and look the party up in your own data |

A consumer on the far side of a broker reads an Initiator that a producer wrote,
and nothing on that path verified it. Were it a Principal, a service method
shared by an endpoint and a consumer, authorizing with `authkit.PrincipalFrom`,
would let a message through on the strength of data nobody checked — an access
check nobody declared, resting on a trust nobody can see. A separate type with no
scopes makes that impossible to write: there is nothing on an Initiator to
authorize with.

So a consumer or a job that needs a decision about a particular user makes it
from **its own data, keyed by the ID**, never from what another service wrote
into a header. The broker, worker and scheduler code does not even import
`authkit`, and a spec keeps it that way.

### Where the value comes from

| The work started from | `Kind()` | `ID()` |
|---|---|---|
| An HTTP or WebSocket request with a session cookie | `app_user` | the caller's subject |
| … with a bearer token (JWT) | `app_user` — a service's client-credentials token included | the caller's subject |
| … with an API key | `api_key` | the caller's subject |
| … with no credential | `unauthenticated` | — |
| A scheduled task | `system` | — |
| A broker message | what its producer wrote, as written | the same |
| A worker job | what the code that enqueued it had | the same |
| A context nobody marked: work that lost track of its origin, or a gRPC call | `unknown` | — |

- The kinds are the CloudEvents `authtype` values, verbatim. Ensoria writes five
  of them. `user` and `service_account` — accounts on the infrastructure, such as
  an IAM user — arrive only from producers that are not Ensoria, and are kept as
  they arrive.
- `system` is a label, not a principal: it holds no permission of any kind.
- The ID is the caller's subject unchanged, so that a consumer can look the party
  up in its own data. Every key listed in `AUTH_API_KEYS` has the same subject,
  so their ID does not tell them apart; a `KeyStore` of your own can give each
  key its own.
- At an entry point the value is derived from the Principal whenever it is read,
  so on a WebSocket connection it follows the caller the latest recheck found.

### The claims an Initiator carries

By default an Initiator carries its kind and its ID and nothing else. Which
claims it carries besides is listed in Go, in
[internal/app/auth/initiator_claims.go](internal/app/auth/initiator_claims.go),
next to the scope policy and for the same reason: which claims leave this service
is a decision about personal data, and it belongs in review — not in an
environment variable that can differ between staging and production by accident.

**That one list decides both what this application reads and what it sends.** A
claim another service sends is invisible here unless it is listed here, and what
this application passes on carries only what is listed. With service A listing
`tenant` and `email`, and this application, B, listing `tenant` only:

| Step | What the Initiator carries |
|---|---|
| A publishes | `{"tenant":"t1","email":"x@example.com"}` |
| B's handler reads, having received it | `{"tenant":"t1"}` |
| B's handler publishes onwards | `{"tenant":"t1"}` |

So a claim B wants to read has to be in B's own list, even when A sends it, and
a service in the middle of a chain that does not list a claim stops it there.
Each dropped name is logged once per process (`initiator_claim_dropped_log`,
with the name and the channel or job, never the value): that is where to look
when a claim you expected is missing. The generated AsyncAPI document says the
same in its description of `ce_authclaims`, so a producing team can learn it
from your document alone.

Refused at startup, whatever the list says: `scope` — an Initiator never
authorizes anything — and the registered JWT claims of RFC 7519 (`iss`, `sub`,
`aud`, `exp`, `nbf`, `iat`, `jti`), which describe the original token rather
than who started the work. `sub` travels as the ID already.

Read the claims with the typed accessors (`String`, `Int`, ...): a value that
crossed a broker has JSON's types.

### What it is, and what it is not

- **A fact as of the moment the work was handed on.** A message published by a
  user who signs out a minute later still says that user started it, and nobody
  checks it again. That is what a record of who did something should say — and
  the reason it must never be the basis for granting anything.
- **Possibly personal data.** The ID is the `sub` claim as the identity provider
  wrote it; an identity provider that puts an email address there sends that
  address to every consumer of every message. So does every claim you list. Keep
  the list short, and prefer opaque identifiers.
- **Not a credential.** Nothing in it lets a consumer act as that party, and
  nothing that would should be added to it.

### Across a message broker

Every message published through an `mbkit.Publication` carries the Initiator of
the context it was published from, and every subscription handler reads it back
with `initiator.From(ctx)`. A consumer that publishes in turn passes the same
value on, so a chain of services goes on knowing who started it. Neither side
writes any code for this.

#### The wire convention

This is everything a producer that is not Ensoria has to write to be understood.
The names and their meanings are those of the CloudEvents authcontext extension,
with the `ce_` prefix of its Kafka binding. **The messages themselves are not
CloudEvents**: only the attribute names and what they mean are shared.

| Header | Value | Written |
|---|---|---|
| `ce_authtype` | the kind: `app_user`, `user`, `service_account`, `api_key`, `system`, `unauthenticated` or `unknown` | always — `unknown` when the producer lost track |
| `ce_authid` | who, within that kind: an account's or a key's identifier | only when there is one |
| `ce_authclaims` | the claims, as a JSON object in plain UTF-8 — not base64, and on one line | only when there are some |

- The names are the same on every broker: AMQP headers on RabbitMQ, NATS
  headers, Kafka record headers, SNS and SQS message attributes of type `String`.
- A message with none of them reads as `unknown`, quietly. That is a producer
  which does not follow the convention, and it is allowed to.
- A message that breaks it reads as `unknown` with a warning
  (`initiator_header_malformed_log`), and is handled all the same: an ID or
  claims without a kind, claims that are not a JSON object, or claims naming
  `scope` or a registered JWT claim.
- A kind not listed above is kept as it is: CloudEvents lets implementations add
  values.
- Claims the receiving application does not list are dropped, as described above.
- `ce_authclaims` must not hold anything that would let a consumer act as that
  party.

Inside the application, the three headers are the framework's alone. They are
removed from the metadata a subscription handler is given, so `initiator.From`
is the one way to read them, and left out of the record of a handler that
panicked. Metadata of your own that names one of them is refused at publish time
(`mbApp.ErrReservedMetadata`): they are written from the context and from
nowhere else, so a hand-written value cannot send another origin than the one
the work has.

#### Trust comes from the broker, not from the headers

Whoever can write to a channel decides everything a message on it says, these
headers included. Nothing at the application layer can be stronger than that — a
token attached to a message is readable by every consumer of that message, and
any of them could attach it to one of their own. So:

- **Decide who may publish with the broker's own authentication and access
  control**, per channel.
- **Do not mix writers you trust differently on one channel.** A channel only
  internal services write to, and one a partner writes to, are two channels with
  two ACLs.
- **Authorize at the entry point** (HTTP, WebSocket), where there is a Principal.
  A consumer that needs a decision about a user looks the ID up in its own data.

#### What a broker can carry

| Broker | Carries it | Worth knowing |
|---|---|---|
| RabbitMQ | yes, as AMQP headers | the headers have to fit in one frame (`frame_max`, 128 KB by default) |
| NATS | yes, as headers | — |
| SNS / SQS | yes, as message attributes | **at most 10 attributes per message**. Ensoria uses up to 3, which leaves 7 for your own metadata |
| Kafka / Redpanda | yes, as record headers | — |
| Kinesis | **no**: it has no headers | the publisher leaves them off and says so once, at startup (`mb_initiator_not_carried_log`); consumers read `unknown` |

The rows for Kafka, Redpanda and Kinesis describe the `mb` library: the template
itself connects to RabbitMQ, NATS and SQS. Ensoria sets no size limit of its own,
and every claim you list makes every message bigger.

#### Publishing around the publication

`mb.Publisher` is in the dependency graph too, and code that injects it and calls
`Publish` directly sends no Initiator at all — besides publishing something the
generated document does not know about. Publish through an `mbkit.Publication`.

### Across the worker queue

A job carries the Initiator of the context it was enqueued with, and its handler
reads it with `initiator.From(ctx)`, as a consumer does. A job enqueued by a
scheduled task runs as `system`, and one retried from the dead-letter queue keeps
the value it was first enqueued with.

**Enqueue with the caller's context, cancellation detached:**

```go
id, err := s.jobQueue.Enqueue(context.WithoutCancel(ctx), "send_report", payload)
```

`context.Background()` loses who started the work — the job runs as `unknown` —
and the caller's `ctx` as it is lets a request that finishes first cancel the
enqueue. `context.WithoutCancel` keeps the values and drops the cancellation.


## API ドキュメントの生成

HTTP API のドキュメントは、**実装から自動生成**します。アノテーションやコメントを書く必要はありません。

```sh
encli generate docai      # LLM 向けドキュメント一式（docs/INDEX.md ほか）
encli generate openapi    # OpenAPI 3.1（docs/openapi.yaml）
```

> These cover the HTTP surface. For the message broker and WebSocket surface,
> see [Messaging documentation](#messaging-documentation) below.

### 仕組み

どちらのコマンドも、`cmd/apidoc-describe` を `go run -tags apidoc_describe` で実行し、
**リフレクションで API 仕様（型・検証ルール・ルーティング宣言）を書き出した中立モデル**を回収してから、
それぞれの形式にレンダリングします。

describe は build tag `apidoc_describe` で本番ビルドから隔離されており、
**DB やメッセージブローカーには接続しません**（接続系はスタブが注入され、fx のライフサイクルも起動しません）。
そのためインフラを立ち上げずにドキュメントを生成できます。

#### Generate with the settings of the environment you are describing

Every generator takes `--env` (`-e`), defaulting to `local`, and it decides more
than which database URL goes unused. **Parts of the document are read out of the
configuration**, so the same code generates different documents from different
environments:

| In the document | Comes from |
|---|---|
| Which security schemes exist at all | `AUTH_MODE`, `AUTH_API_KEYS` / `AUTH_KEYSTORE`, `AUTH_SESSION_STORE` |
| The API key header name, the session cookie name | `AUTH_API_KEY_HEADER`, `AUTH_SESSION_COOKIE_NAME` |
| The whole CORS and browser-security section | `CORS_*` |
| The server URL — `Environments`, and AsyncAPI's WebSocket server | `HTTP_PUBLIC_URL` |

A document generated with `-e local` therefore describes a local deployment. If
`AUTH_SESSION_STORE` is unset there and set in production, the published document
says the API has no session cookie — which is wrong in the direction a reader
acts on.

**Set `HTTP_PUBLIC_URL` in every deployed environment.** It is the address callers
reach the application on — not where the process listens, which behind an ingress
is a different thing entirely, and which is what the rest of the `HTTP_` keys
describe. Nothing dials it: it exists so the generated documents can say where
the API is.

```sh
HTTP_PUBLIC_URL=https://api.example.com
```

Unset, it falls back to `http://localhost:<HTTP_PORT>`, which is right on a
developer's machine and reads as an obvious placeholder anywhere else. The
AsyncAPI WebSocket server follows the same setting and translates the scheme, so
an application on `https://` publishes `wss://` — publishing `ws` there would
tell a browser to open a connection it refuses as mixed content.

```sh
encli generate openapi -e production
encli generate docai -e production
```

**This has to run where that environment's settings resolve.** On a fresh
checkout only `-e local` does: `internal/config/production.yml` expects values a
deployment supplies, and describe fails naming the first key it could not find
rather than generating a document from half a configuration. So the place for
the command above is the pipeline that already holds those values — the same one
that deploys — not a developer's machine.

Nothing connects, in any environment: describe injects stubs for every
infrastructure type and never starts the fx lifecycle. `-e production` reads that
environment's configuration and nothing more.

### Adding a dependency that describe has to stub

describe registers no real infrastructure. It builds the DI graph from the module
constructors plus one fixed list of stubs in
[internal/app/bootstrap/describe/stubs.go](internal/app/bootstrap/describe/stubs.go).
So when a module — a controller, service, repository, job or task — starts
injecting an infrastructure type that list does not carry, resolution fails, and
the generator names the type it could not build:

```
apidoc-describe: describe: resolve http modules: ... missing type: cache.Cache

describe has no stub for: cache.Cache
Add one for each to internal/app/bootstrap/describe/stubs.go
```

**Add a stub for the named type to `stubs.go`, in the same change that introduces
the dependency.** `apidoc-describe` and `msgdoc-describe` share that one list, so
a single entry covers both.

**A stub is never executed.** describe reads declarations: it runs no handler, job
or subscription, and it never starts the fx lifecycle. All a stub has to do is be
constructible, so an in-memory implementation from the library, a zero value, or a
no-op fake is enough — it does not have to behave like the real thing.

`stubs.go` carries every type `server.Run` or `scheduler.Start` provides that a
module can inject, whether or not a module injects one today. Carrying only what
is currently used is what left the hole in the first place: the answer to "does
anything inject this" changes the moment somebody adds a dependency, and `fx`
builds lazily, so nothing notices until some module actually reaches the type.

The specs in that package resolve both graphs, so a missing stub turns
`go test ./internal/app/bootstrap/describe/...` red as well. Without them the only
thing that broke was document generation — a path most work never touches, which
is why the last gap went unnoticed until somebody regenerated the documents.

### 生成物の元になる宣言

型から導けない情報は、コードの宣言が唯一の出所です。ドキュメントに `TODO` が出たら、
対応する宣言が未記入だという意味です。

| 出力される内容 | 宣言する場所 |
|---|---|
| API のタイトル・バージョン・概要・ライセンス | [internal/app/apiinfo](internal/app/apiinfo/apiinfo.go) |
| 概要・説明・フィールドの意味・関連エンドポイント | `restkit.Endpoint` の `Summary` / `Description` / `FieldDocs` / `Related` |
| 副作用・冪等性・前提条件・認可スコープ | `restkit.Endpoint` の `Behavior` |
| エンドポイント固有のエラー | `restkit.Endpoint` の `Errors` |
| リクエスト/レスポンスの型・必須・制約 | 型パラメータ `Endpoint[Req, Res]` と `BodyRules` / `PathRules` / `QueryRules` |

`internal/app/apiinfo/apiinfo.go` はプロジェクトごとに書き換える前提のファイルです。
既定値はプレースホルダなので、**API の名前・バージョン・ライセンスは最初に設定してください**。

### 上書きされないファイル

生成物には目印（docai はメタスタンプ行、OpenAPI は `x-generated`）が入ります。
目印の無い既存ファイルは**手書きとみなして上書きしません**ので、`docs/` 配下に手書きの補足を置けます。


## Messaging documentation

The messaging surface — what the application consumes from and publishes to a
message broker, and what flows over its WebSocket channels — is generated the
same way the HTTP surface is: from the implementation, with no annotations.

```sh
encli generate asyncapi    # AsyncAPI 3.0 (docs/asyncapi.yaml)
```

Every operation is written from this application's own point of view, so `send`
always means this application sends and `receive` that it consumes. Without that
fixed perspective, a channel with a producer and a consumer reads ambiguously.

`msgdoc-describe` resolves its declarations the same way `apidoc-describe` does,
from the same stub list — so when a module gains an infrastructure dependency, see
[Adding a dependency that describe has to stub](#adding-a-dependency-that-describe-has-to-stub).

### What it reads

Generation reflects over declarations, so a channel only appears in the document
if it was declared. Three kinds of declaration exist:

| Declaration | What it describes |
|---|---|
| `mbkit.Subscription[Msg]` | one broker subscription (a `receive` operation) |
| `mbkit.PublicationSpec[Msg]` | one broker publication (a `send` operation) |
| `wskit.Channel` | one WebSocket path and its message catalog, in both directions |

These are not documentation-only. A subscription's handler is reached through
its declaration, a publication is the only way the application publishes, and a
WebSocket message reaches application code only through its declared receiver.
Changing the code without the declaration does not compile, which is what keeps
the document from drifting away from what runs.

### The WebSocket envelope

A WebSocket path carries many kinds of message in both directions, and the frame
itself says nothing about which one it is. Every message is therefore wrapped in
a fixed envelope, which supplies that discriminator once:

```json
{"type": "user.echo", "data": {"message": "hi"}}
```

`wskit` parses it, routes the message to the receiver declared under that name,
validates the payload, and calls the handler with the decoded value. A message
that cannot be decoded, or whose type is not declared, is answered with an error
message and the connection stays open — one bad message from a client should not
cost it every other message on the socket.

### Where the facts come from

As with the HTTP documents, anything no type can express has to be declared.
A `TODO` in the output means the corresponding declaration is empty.

| Output | Declared in |
|---|---|
| Title, version, summary, license | [internal/app/apiinfo](internal/app/apiinfo/apiinfo.go) |
| Summary, description, field meanings, related operations | `Summary` / `Description` / `FieldDocs` / `Related` on the declaration |
| Side effects, idempotency, preconditions, ordering | `Behavior` on the declaration |
| Delivery guarantee | `Behavior.Delivery` on the mb declaration |
| Payload type, required fields, constraints | the type parameter and `BodyRules` |
| Who may connect to a WebSocket channel, and what a received message asks of its sender | `Security` on `wskit.Channel` (or `wskit.Raw`) and on `wskit.ReceiveOpts` |
| The claims the Initiator headers may hold | [internal/app/auth/initiator_claims.go](internal/app/auth/initiator_claims.go) |
| Scope implications | the scope policy in [internal/app/auth/scopes.go](internal/app/auth/scopes.go) |
| Broker and WebSocket endpoints | `BROKER_*`, and `HTTP_PUBLIC_URL` (from `HTTP_PORT` when it is unset), in the environment configuration |
| How a client authenticates to the broker — the kind, never the credential | the `BROKER_*` credentials in the environment configuration |
| The WebSocket recheck interval | `AUTH_WS_RECHECK_INTERVAL` in the environment configuration |

The delivery section carries two things: the guarantee the author declared, and
the settings the subscribe/publish options actually resolve to. Both are kept
because they can disagree — a document showing only the prose would hide a
subscription whose options contradict it.

### Who may connect, in the document

AsyncAPI has a place for how a client authenticates and none for most of the
rest, so the document uses both its own fields and extensions:

| Where | What it says |
|---|---|
| A broker server's `security` | how a client authenticates to the broker: `userPassword`, `plain`, `scramSha256` or `scramSha512`. Only the kind is written, never a credential |
| A broker server's `x-unsupported-security` | the kinds AsyncAPI has no type for — a NATS token, AWS IAM on SQS, SNS and Kinesis — which in `security` would make a parser reject the whole document |
| A WebSocket operation's `security` | the credentials its channel accepts, as alternatives: any one of them is enough |
| A WebSocket operation's `x-security` | what `security` cannot say: `public: true`, the `scopes` required, and accepted kinds AsyncAPI has no type for (`unsupported_schemes`) |
| A received WebSocket message's `x-security` | what it asks of its sender beyond the channel: `requires_caller`, `scopes` |
| Every broker message's `headers` | the [Initiator headers](#the-wire-convention), with the claims `ce_authclaims` may hold |
| `x-conventions` | what holds everywhere: the scope implications, what the Initiator headers are and are not, how a WebSocket connection is authenticated, which origins a handshake is accepted from and every way one is refused, the error message and every code it carries, and the recheck interval with the close codes |

encli's own tests validate what it generates against the official AsyncAPI 3.0
schema: the extensions add to the document without making it one an AsyncAPI
tool refuses.

### Not overwritten

Generated documents carry an `x-generated` marker, and a file without one is
treated as hand-written and never overwritten, exactly as for OpenAPI.

> `encli generate docai --messaging` (DocAI Messaging) is not supported yet, as
> that format is still a draft. Use `encli generate asyncapi` for the messaging
> surface in the meantime.


## サーバタイムアウト

HTTPサーバのタイムアウトは **2層** で構成されています。値はすべて config（環境変数）から設定でき、duration 文字列（例: `"30s"`, `"2m"`）で指定します。

### Layer 1: コネクションレベル（`http.Server`）

[internal/app/http/http.go](internal/app/http/http.go) の `NewHTTPApp` で `http.Server` に設定されます。

| 環境変数 | フィールド | 既定値 | 説明 |
|---|---|---|---|
| `HTTP_READ_HEADER_TIMEOUT` | `ReadHeaderTimeout` | `10s` | リクエストヘッダ読み込みの上限（Slowloris 対策） |
| `HTTP_READ_TIMEOUT` | `ReadTimeout` | `30s` | リクエスト全体（ボディ含む）の読み込み上限 |
| `HTTP_WRITE_TIMEOUT` | `WriteTimeout` | `0`（無効） | レスポンス書き込み全体の絶対 deadline |
| `HTTP_IDLE_TIMEOUT` | `IdleTimeout` | `120s` | keep-alive のアイドル上限 |

> ⚠️ **`WriteTimeout` は既定で 0（無効）です。** これはレスポンス書き込み全体の絶対 deadline であり、SSE・WebSocket・大きなファイルダウンロードのような長時間接続を切断してしまうためです。リクエスト単位のタイムアウトは Layer 2 で制御します。

### Layer 2: リクエスト単位（pipeline）

| 環境変数 | フィールド | 既定値 | 説明 |
|---|---|---|---|
| `HTTP_HANDLER_TIMEOUT` | `HandlerTimeout` | `30s` | コントローラ/ミドルウェアチェーンの実行（=レスポンスの計算）の上限。0 で無効 |

超過するとクライアントへ `503 Service Unavailable` を返します（[newHTTPPipeline](internal/app/http/http.go) で `pipeline.HTTP.Timeout` / `TimeoutResponse` として注入）。

- **ストリーミング・WebSocket は対象外**です。ストリーミング/ファイルレスポンスは「計算」の後に書き込まれるため上限の対象外、WebSocket は別ルータ（`wsrouter`）のため影響を受けません。
- **重要**: タイムアウトでクライアントにはレスポンスが返りますが、打ち切られたコントローラの処理自体を中断させるには、コントローラが `r.Context()` を下流（DB クエリ・外部 HTTP 呼び出し等）へ伝播させる必要があります。詳細は `rest` の README「Request Timeout」を参照してください。

The answer is `restkit.TimeoutResponse`, built for each request by
`newHTTPPipeline` in [internal/app/http/http.go](internal/app/http/http.go). A
handler that fails after it was sent is still recorded, with
`outcome = "timed_out"` (see [What to alert on](#what-to-alert-on)).

A client that leaves while its handler is still running ends the wait as well,
and is sent nothing, since nobody is left to read it: its `access_log` says
`client_gone` with `status_code` 0, and a handler that fails afterwards is
recorded with `outcome = "client_gone"`.

**A streamed body keeps the request's deadline.** The timeout does not cut a
stream short by itself, but `r.Context()` is still the context with the
`HTTP_HANDLER_TIMEOUT` deadline while the body is written, so a stream that
stops when the context is done ends at the timeout. A stream meant to outlive
it needs a pipeline of its own with no timeout; the `rest` README's "Streaming
Responses and WebSocket" section explains how, and why
`context.WithoutCancel` is not the answer.

## The gRPC server

The gRPC server is built in [internal/app/grpc/grpc.go](internal/app/grpc/grpc.go)
and reads its settings from config, the same way the HTTP server does.

**There is no `GRPC_ENABLED`.** Whether this application serves gRPC is decided
by whether `server.Run` registers the gRPC app in its invocations — the same
switch the worker, the scheduler and the message broker have. A flag would be a
second answer to the same question, and the pair would eventually disagree:
`GRPC_ENABLED=true` with the invocation deleted is a setting that says the
server is on while nothing is listening. An application that does not serve gRPC
deletes the invocation, and then no port is opened either.

| Key | Default | What it does |
|---|---|---|
| `GRPC_PORT` | `50051` | The port the server listens on |
| `GRPC_REFLECTION` | unset | Three-state; see below |
| `GRPC_GRACEFUL_STOP_TIMEOUT` | unset | A gRPC-specific grace period for in-flight calls |
| `GRPC_MAX_RECV_MSG_SIZE` / `GRPC_MAX_SEND_MSG_SIZE` | unset | Message size caps, in bytes |
| `GRPC_KEEPALIVE_TIME` / `GRPC_KEEPALIVE_TIMEOUT` | unset | Server-side keepalive pings |
| `GRPC_KEEPALIVE_MIN_TIME` / `GRPC_KEEPALIVE_PERMIT_WITHOUT_STREAM` | unset / `false` | The client-side limits that go with them |
| `GRPC_LOG_SUCCESS_SAMPLE_RATE` | `0.3` | The share of *successful* calls that are logged, `0`–`1` |
| `GRPC_LOG_MAX_HEADER_VALUE_LEN` | `64` | The length a logged header value is truncated to |

An unset limit or keepalive duration leaves grpc-go's own default in place —
this template does not pick a message size for every application built from it.
`GRPC_GRACEFUL_STOP_TIMEOUT` unset means the shutdown is bounded by the
application's stop deadline, as it was before the setting existed; set it to
give gRPC a *shorter* grace period, so that a long-running stream cannot spend
the whole shutdown budget.

### `GRPC_REFLECTION` has three states

Reflection lets `grpcurl` and IDE clients discover the services this server
exposes without a `.proto` file, which makes it a development convenience and a
production exposure at once.

| Value | Meaning |
|---|---|
| unset | `local` and `development` serve it; everything else does not |
| `true` | Served, whatever the environment |
| `false` | Not served, whatever the environment |

The environment default is the safe one, and the setting overrules it in both
directions: on, to debug a staging deployment; off, for a development
deployment that is reachable from outside.

### What stays in code

`LogConfig` in [internal/app/grpc/log_config.go](internal/app/grpc/log_config.go)
keeps the header policy — which headers are logged, which are masked, what they
are masked with, which method prefixes are skipped. Those are this
application's rules: they are reviewed next to the services they describe, and
they do not change because a deployment moved. Only the two values a deployment
genuinely changes — how much successful traffic is logged, and how far a header
value is truncated — come from config.

`GRPC_LOG_SUCCESS_SAMPLE_RATE=0` means no successful call is logged; failures
still are. The interceptor reads a zero sample rate as "not configured" and
would log everything, so `NewGRPCServer` honors the setting by handing it
success loggers that write nothing.

TLS is not configured here. The server serves plaintext behind whatever
terminates TLS in front of it.

## Caching a read (`enscache.Cache`)

The application cache is a tiered store: a bounded in-process L1 (otter) over a
shared L2 (Redis), built in
[internal/infra/cache/cache.go](internal/infra/cache/cache.go) and injected as
`enscache.Cache`. `internal/query/user_post` is the worked example.

### The shape a read-through cache wants

```go
func (s *userPostService) GetByID(ctx context.Context, id int64) (*record.UserPostRecord, error) {
	return enscache.GetOrSetFunc(ctx, s.cache, cacheKey(id), cacheTTL,
		func(ctx context.Context) (*record.UserPostRecord, error) {
			return s.repository.GetByID(ctx, id)
		})
}
```

`GetOrSetFunc` returns the cached value on a hit, and otherwise runs the
function, stores what it returns and hands it back. The repository is therefore
consulted only on a miss, and only once per key even when several requests miss
at the same time.

An error from the function is returned as-is and **nothing is stored**, so one
unlucky moment never becomes the answer for as long as the entry would live.

Two things follow from adding the cache:

- **The method takes a `ctx`.** The read now reaches Redis, and a caller that
  goes away should stop the work it started.
- **The method returns an `error`.** The record itself may be incapable of
  failing, but the L2 is a network hop; a caller has to hear about a Redis that
  is unreachable rather than have it read through silently.

### Keys

A key has to name **every input the value depends on**. `GetByID` depends only
on the id, so that is all the key carries:

```go
const cacheKeyNamespace = "user_post"

func cacheKey(id int64) string {
	return fmt.Sprintf("%s:%d", cacheKeyNamespace, id)
}
```

A read that also varied by, say, a locale or by who is asking would have to put
those in the key too — otherwise two different answers overwrite each other and
one caller is served the other's.

The store prepends its own `cacheKeyPrefix` (`"app"`), so the key a Redis
instance actually holds is `app:user_post:42`. The namespace only has to be
unique among the modules of one application.

### Two different TTLs

| Setting | What it bounds |
|---|---|
| `cacheTTL` in the module | how stale the cached value may be — a question about the data |
| `CACHE_NEAR_TTL` | how long one replica's in-process L1 copy may differ from the shared L2 |

### Invalidation

This example is a read-only query module, so it lets entries expire. An
application that also writes has a better option: **delete the key where the
write happens.**

```go
// In the module that writes, after the write succeeds.
func (s *postService) Update(ctx context.Context, post *record.PostRecord) error {
	if err := s.repository.Update(ctx, post); err != nil {
		return err
	}

	// The reader would otherwise serve the old value until its TTL runs out.
	return s.cache.Delete(ctx, cacheKey(post.ID))
}
```

Two things make this work, and both are easy to get wrong:

- **The writer and the reader have to build the key the same way.** They are
  usually in different modules, so the key builder belongs somewhere both can
  reach rather than copied into each.
- **Delete after the write succeeds, not before.** Deleting first leaves a
  window where a read can repopulate the entry from the old data and then the
  write lands, leaving a cache that disagrees with the database until the TTL
  expires.

A TTL is still worth setting even with invalidation in place: it is what bounds
the damage when a delete is missed.

### Why anything is injected at all

`fx` builds lazily, so a constructor nothing depends on never runs. Before this
example existed, `NewDefaultCache` was provided but unused — which meant a
misconfigured cache Redis stayed invisible until somebody wrote the first cached
read. With the injection in place, startup dials it and says so:

```
{"level":"INFO","msg":"Redis connection verified","purpose":"cache","addr":"localhost","db":2}
```

### Inject `enscache.Cache`, not the Redis client

A module can reach the raw `*redis.Client` as well — `server.Run` provides the
worker's client unnamed — but a module that injects it will run under `server` and
fail to start under `scheduler`:

| | `*redis.Client` | `enscache.Cache` |
|---|---|---|
| `server.Run` | provided unnamed | provided |
| `scheduler.Start` | only named: `workerCache`, `schedulerCache` | provided |

`scheduler.Start` registers both of its clients through `dikit.ProvideNamed`, so
an unnamed `*redis.Client` has no provider there and the scheduler dies at startup
with `missing type: *redis.Client` — while the HTTP application, built from the
same modules, has been running fine the whole time.

Inject `enscache.Cache`. Both applications provide it unnamed, it is the
abstraction the codec and the L1/L2 tiering live behind, and it leaves the raw
handle and its connection lifecycle owned by one place.

describe stubs `*redis.Client` too, so document generation will not catch this for
you: it fails at scheduler startup, not at generation time.


## .envファイルの注意事項

`.env`ファイルは、ローカル環境、テスト環境でのみ利用することが想定されています。
それ以外の環境が、`.env`の値を使うことを想定せずに実装してください。

特に、`encli build migration`で出力する設定ファイルには、`.env`は含まれません。




## Failing at startup

Everything the application assembles at startup runs inside fx, and fx has one
way of being told that something is wrong: a returned `error`. Constructors and
invocations use it. **Do not call `log.Fatal`, `panic` or `os.Exit` from a
constructor or an invocation.**

```go
// Constructor: it produces a value, so it returns (T, error).
func NewThing(lc dikit.LC) (*Thing, error) {
	params, err := registry.ModuleParams("default")
	if err != nil {
		return nil, fmt.Errorf("default config parameters not found: %w", err)
	}
	...
}

// Invocation: it may produce a value or nothing, and returns an error either way.
func StartThing(thing *Thing) error { ... }
```

The reason is what an operator sees when the application refuses to start.
`dikit.ProvideAndRun` hands the failure back to `main`, which writes exactly one
structured record through the configured logger and exits 1:

```json
{"level":"ERROR","msg":"server exited abnormally","error":"... : dial tcp [::1]:5432: connect: connection refused"}
```

`log.Fatal` would write an unstructured line to stderr instead, outside the log
setup, and its `os.Exit` would cut the shutdown short. Writing the reason only
through fx's own event log is no better: that log is on solely when
`LOG_LEVEL=debug`, so in every other environment the failure would be silent.

The same applies to a startup check. An `OnStart` hook that cannot reach what it
needs returns an error, and fx rolls back the hooks that had already started:

```go
lc.Append(dikit.Hook{
	OnStart: func(ctx context.Context) error {
		if err := conn.Ping(ctx); err != nil {
			return fmt.Errorf("cache connection check failed: %w", err)
		}
		return nil
	},
})
```

### A server that dies after it has started

Once the application is running, a long-lived server that dies is not a startup
failure and has no error to return — it is running in its own goroutine. It logs
why and asks for shutdown **with an exit code**:

```go
if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
	loggear.Error("HTTP server stopped unexpectedly", "error", err)
	_ = shutdowner.Shutdown(dikit.ExitCode(1))
}
```

`dikit.ExitCode` is what makes the process exit non-zero. Without it the shutdown
is indistinguishable from a clean one: the process ends with 0, and a supervisor
set to restart on failure (systemd's `Restart=on-failure`, a Kubernetes
`restartPolicy`) reads that as a deliberate stop and leaves the application down.

The result is two records — the reason, and the exit:

```json
{"level":"ERROR","msg":"HTTP server stopped unexpectedly","error":"listen tcp :8080: bind: address already in use"}
{"level":"INFO","msg":"server exited with requested exit code","code":1}
```

The error record is yours to write: `main` only reports *that* the application
asked to exit with a code, never *why*.
