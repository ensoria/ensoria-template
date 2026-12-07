package ws

import (
	"errors"
	"fmt"

	"github.com/ensoria/config/pkg/appconfig"
	"github.com/ensoria/config/pkg/registry"
	"github.com/ensoria/ensoria-template/internal/middleware"
	"github.com/ensoria/ensoria-template/internal/plamo/authkit"
	"github.com/ensoria/ensoria-template/internal/plamo/dikit"
	"github.com/ensoria/ensoria-template/internal/plamo/initiator"
	"github.com/ensoria/ensoria-template/internal/plamo/wskit"
	"github.com/ensoria/rest/pkg/rest"
	"github.com/ensoria/websocket/pkg/wsconfig"
	"github.com/ensoria/websocket/pkg/wsorigin"
	"github.com/ensoria/websocket/pkg/wsrouter"
	"go.uber.org/fx"
)

// defaultModule is the configuration module the trusted origins are read from.
// They belong to the application rather than to one channel.
const defaultModule = "default"

// corsAllowOriginKey is the setting the trusted origins are read from. The
// errors about them name it, since it is where they are fixed.
const corsAllowOriginKey = "CORS_ALLOW_ORIGIN"

// CreateWSRouter collects the WebSocket modules and puts three checks in front
// of every upgrade: where the handshake came from, who is making it, and
// whether the channel admits them (the channel's wskit.SecuritySpec — nil
// requires a caller, only Public opens a channel).
//
// Guarding here rather than in each module is deliberate: a module added later
// cannot forget the guards, which would otherwise leave that endpoint reachable
// without them.
//
// ⚠ The guards go in front of the channel's own pre-upgrade middlewares, not
// after them. A middleware a channel adds (one that looks a room up, say) must
// never run for a handshake that is going to be refused, or it would act for a
// caller nobody verified.
//
// It refuses to build a router for channels whose declarations cannot be
// served as written (see checkChannelSecurity), so the mistake stops the
// process at startup rather than refusing every handshake. It refuses, too,
// channels that set on their Upgrader what the application sets for every
// channel (see checkUpgraderSettings), rather than overwriting what they
// wrote.
//
// A connection is then kept from outliving the credential it was opened with
// (wskit.CallerWatch): a token's connection ends at its exp, and a session's or
// an API key's is asked about again every settings.RecheckInterval — ended
// when the credential is gone, or when the caller no longer meets the channel.
// Every OnMessage, OnPong, OnClose and OnError sees the caller the latest
// recheck found. Raw channels are watched the same way. Nil settings means the
// configuration's defaults.
//
// The trusted origins are taken as an argument rather than read here, so that
// the check can be exercised against an origin list a test chose.
//
// ⚠ The origin check runs first, and it has to. A handshake from a page on
// another site is refused before the session store is asked about the cookie
// the browser attached to it — and refusing it is not optional the way it is
// for an ordinary GET: the same-origin policy does not apply to WebSocket
// connections, so a page anywhere can open one and read everything it carries.
// See middleware.UpgradeOrigin. The same policy is set on every module's
// Upgrader, so the library refuses such a handshake at the upgrade as well,
// whatever happens to the guards.
//
// A handshake the library refuses itself — one that is not a WebSocket
// handshake at all, say — is answered in the shared error shape the guards
// use (see handshakeFailure), so a client reads one shape whichever check
// refused it.
func CreateWSRouter(
	modules []*wskit.Module,
	verifier authkit.Verifier,
	origins *middleware.Origins,
	scopes authkit.ScopeExpander,
	claims *initiator.ClaimSet,
	settings *appconfig.AuthWebSocket,
) (*wsrouter.Router, error) {
	if err := checkChannelSecurity(modules, verifier); err != nil {
		return nil, err
	}
	if err := checkUpgraderSettings(modules); err != nil {
		return nil, err
	}

	interval := appconfig.DefaultWebSocketRecheckInterval
	if settings != nil {
		interval = settings.RecheckInterval
	}
	watch, err := wskit.NewCallerWatch(verifier, scopes, interval)
	if err != nil {
		return nil, err
	}

	policy := originPolicy(origins)
	deps := &upgradeGuardDeps{policy: policy, verifier: verifier, scopes: scopes, claims: claims, watch: watch}
	runtime := make([]*wsconfig.Module, 0, len(modules))
	for _, m := range modules {
		rm := m.RuntimeModule()
		guards := make([]rest.Handler, 0, len(upgradeGuardChain))
		for _, g := range upgradeGuardChain {
			guards = append(guards, g.Build(deps, m))
		}
		rm.HTTPMiddlewares = append(guards, rm.HTTPMiddlewares...)
		// A copy of the one policy. The Allowed slice is shared, which is
		// safe because nothing changes it once the router is built.
		rm.Upgrader.Origin = *policy
		rm.Upgrader.FailureResponse = handshakeFailure
		watch.Install(rm, m.Security())
		runtime = append(runtime, rm)
	}

	return &wsrouter.Router{
		Modules: runtime,
	}, nil
}

// originPolicy is the origin rule for every handshake, built from the origins
// the deployment claims. The guard in front of the channels and the library's
// own check at the upgrade are both given it, so that the two cannot judge a
// handshake differently.
//
// ⚠ Both halves of the setting are carried over: the origins written out, and
// whether the wildcard claims every other one. A deployment that writes the
// wildcard has to keep working, and one that writes a list has to keep
// refusing everything off it.
func originPolicy(origins *middleware.Origins) *wsorigin.Policy {
	return &wsorigin.Policy{Allowed: origins.Named(), AllowAny: origins.Wildcard()}
}

// The names the generated document gives the handlers every handshake passes
// before the upgrade.
const (
	GuardUpgradeOrigin   = "upgrade-origin"
	GuardAuthUpgrade     = "auth-upgrade"
	GuardChannelSecurity = "channel-security"
	GuardCallerWatch     = "caller-watch"
)

// upgradeGuard is one handler every handshake passes before the upgrade, with
// the name the generated document gives it.
type upgradeGuard struct {
	Name  string
	Build func(d *upgradeGuardDeps, m *wskit.Module) rest.Handler
}

// upgradeGuardDeps is what the guards are built from.
type upgradeGuardDeps struct {
	policy   *wsorigin.Policy
	verifier authkit.Verifier
	scopes   authkit.ScopeExpander
	claims   *initiator.ClaimSet
	watch    *wskit.CallerWatch
}

// upgradeGuardChain is what runs on every handshake, in order. The order is
// the point of keeping it in one list:
//
//   - the origin check first, so a handshake from another site is refused
//     before the session store is asked about the cookie it carried;
//   - the credential check, then the channel's declaration, which reads the
//     caller the credential check found;
//   - the caller watch last, so that only a handshake every check admitted is
//     followed for the life of its connection.
var upgradeGuardChain = []upgradeGuard{
	{
		Name:  GuardUpgradeOrigin,
		Build: func(d *upgradeGuardDeps, _ *wskit.Module) rest.Handler { return middleware.UpgradeOrigin(d.policy) },
	},
	{
		Name: GuardAuthUpgrade,
		Build: func(d *upgradeGuardDeps, _ *wskit.Module) rest.Handler {
			return middleware.AuthUpgrade(d.verifier, d.scopes, d.claims)
		},
	},
	{
		Name: GuardChannelSecurity,
		Build: func(_ *upgradeGuardDeps, m *wskit.Module) rest.Handler {
			return middleware.ChannelSecurity(m.Security())
		},
	},
	{
		Name:  GuardCallerWatch,
		Build: func(d *upgradeGuardDeps, _ *wskit.Module) rest.Handler { return d.watch.Track() },
	},
}

// UpgradeGuardNames names, in order, what runs on every handshake before the
// upgrade. The generated documentation reads it, which is why it is derived
// from the chain rather than kept beside it. A fresh slice is returned.
func UpgradeGuardNames() []string {
	names := make([]string, 0, len(upgradeGuardChain))
	for _, g := range upgradeGuardChain {
		names = append(names, g.Name)
	}
	return names
}

// NewTrustedOrigins reads which origins this deployment calls its own frontend.
//
// It is in the dependency graph rather than read where it is used so that the
// answer is resolved once, by one reading of CORS_ALLOW_ORIGIN, and handed to
// everything that needs it — the CORS middleware, the cross-origin check, and
// the upgrade guard above. They disagree about who the frontend is only if they
// are allowed to work it out separately.
//
// The reading is refused when it names an origin no browser sends (see
// parseTrustedOrigins), so that all of them start from origins that can match.
func NewTrustedOrigins() (*middleware.Origins, error) {
	params, err := registry.ModuleParams(defaultModule)
	if err != nil {
		return nil, fmt.Errorf("ws: reading the %s configuration: %w", defaultModule, err)
	}
	return parseTrustedOrigins(params.CORS.AllowOrigin())
}

// parseTrustedOrigins reads CORS_ALLOW_ORIGIN, and refuses every origin it
// names that is not written exactly the way a browser sends it in the Origin
// header (wsorigin.ValidateEntry): "https://App.Example.com", say, or
// "https://app.example.com/".
//
// ⚠ Such a value is not an error anywhere else. CORS, the cross-origin check
// and the WebSocket upgrade all compare the Origin header with it exactly, so
// it simply never matches, and the frontend it was meant for is refused by
// all three with nothing said at startup. Refusing it here, where the setting
// is read once, stops it for all three, and names the setting to fix.
//
// The wildcard is not checked: it is read as "every site" rather than listed.
func parseTrustedOrigins(allowOrigin string) (*middleware.Origins, error) {
	origins := middleware.ParseOrigins(allowOrigin)

	var invalid []error
	for _, origin := range origins.Named() {
		if err := wsorigin.ValidateEntry(origin); err != nil {
			invalid = append(invalid, withoutPolicyAdvice(err))
		}
	}
	if len(invalid) > 0 {
		return nil, fmt.Errorf("%s names origins no browser sends, so CORS, the cross-origin check and "+
			"the WebSocket upgrade would never match them: write each one exactly as a browser sends it "+
			"in the Origin header, comma-separated:\n%w",
			corsAllowOriginKey, errors.Join(invalid...))
	}
	return origins, nil
}

// withoutPolicyAdvice drops from a refused origin what the library suggests
// setting on a wsorigin.Policy instead ("use AlsoAllow to match subdomains"),
// and keeps why it was refused and how to write it.
//
// ⚠ The advice does not hold here. A deployment names its origins in
// CORS_ALLOW_ORIGIN and has no Policy of its own to set: a channel that sets
// one is refused at startup (see checkUpgraderSettings), and a Policy would
// reach the WebSocket upgrade only, never CORS or the cross-origin check.
func withoutPolicyAdvice(err error) error {
	var invalid *wsorigin.InvalidEntryError
	if !errors.As(err, &invalid) {
		return err
	}
	refused := *invalid
	refused.Alternative = ""
	return &refused
}

// NewWebSocketSettings reads how live WebSocket connections are kept from
// outliving their credentials (AUTH_WS_RECHECK_INTERVAL).
func NewWebSocketSettings() (*appconfig.AuthWebSocket, error) {
	params, err := registry.ModuleParams(defaultModule)
	if err != nil {
		return nil, fmt.Errorf("ws: reading the %s configuration: %w", defaultModule, err)
	}
	return params.Auth.WebSocket, nil
}

// InjectWSModules tags the first parameter as the WebSocket module group. The
// remaining parameters (the credential verifier, the CORS settings) are
// resolved by type.
func InjectWSModules(f any) any {
	return fx.Annotate(f, fx.ParamTags(dikit.GroupTagWSModules, ``))
}
