package ws

import (
	"errors"
	"fmt"

	"github.com/ensoria/ensoria-template/internal/plamo/wskit"
)

// whereChannelsConfigure is where a channel's author sets its Upgrader, for
// the errors that ask them to take a setting out.
const whereChannelsConfigure = "the channel (its Channel.Configure, or the module given to wskit.Raw)"

// checkUpgraderSettings refuses channels that set on their Upgrader what the
// application sets for every channel:
//
//   - Origin, the sites a handshake may come from. Every channel is given the
//     origins CORS_ALLOW_ORIGIN names, the ones CORS and the cross-origin
//     check trust as well, so that the three cannot disagree about which site
//     is this application's frontend. A channel that listed others would be
//     overruled by the origin guard in front of it, and one that could widen
//     the list for itself would also slip past the startup check that keeps a
//     wildcard away from cookie authentication.
//   - FailureResponse, how a handshake the library refuses is answered. Every
//     channel answers in the shared error shape (see handshakeFailure), as
//     the guards in front of it do, so that a client reads one shape
//     whichever check refused it.
//
// ⚠ Overwriting the channel's setting instead would leave its author with a
// line that does nothing and no word of why. A channel that needs fewer
// origins than the application admits can still refuse the rest, in one of
// its HTTPMiddlewares, which run after the origin guard.
//
// An Origin counts as set when it differs from the zero value
// (wsorigin.Policy.IsZero), so a channel cannot spell out "this host only"
// either — which is what it would get anyway when CORS_ALLOW_ORIGIN is empty.
func checkUpgraderSettings(modules []*wskit.Module) error {
	var origin, failure []string
	for _, m := range modules {
		rm := m.RuntimeModule()
		if !rm.Upgrader.Origin.IsZero() {
			origin = append(origin, rm.Path)
		}
		if rm.Upgrader.FailureResponse != nil {
			failure = append(failure, rm.Path)
		}
	}

	var errs []error
	if len(origin) > 0 {
		errs = append(errs, fmt.Errorf("WebSocket channels %s set Upgrader.Origin, which the application sets "+
			"for every channel from %s, the origins CORS and the cross-origin check trust as well: "+
			"remove it from %s, and name the origins to admit in %s "+
			"(to admit fewer on one channel, refuse the others in one of its HTTPMiddlewares)",
			quoteList(origin), corsAllowOriginKey, whereChannelsConfigure, corsAllowOriginKey))
	}
	if len(failure) > 0 {
		errs = append(errs, fmt.Errorf("WebSocket channels %s set Upgrader.FailureResponse, which the "+
			"application sets for every channel so that a refused handshake is answered in the shared error shape, "+
			"whichever check refused it: remove it from %s",
			quoteList(failure), whereChannelsConfigure))
	}
	return errors.Join(errs...)
}
