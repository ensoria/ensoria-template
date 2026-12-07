package ws

// CheckChannelSecurity exposes the startup check to the suite, so its rules can
// be exercised without building a router around them.
var CheckChannelSecurity = checkChannelSecurity

// ParseTrustedOrigins exposes the reading of CORS_ALLOW_ORIGIN that
// NewTrustedOrigins makes, so it can be exercised without the process-wide
// configuration.
var ParseTrustedOrigins = parseTrustedOrigins

// HandshakeFailure exposes the answer to a handshake the library refuses, so
// each cause can be put to it directly.
var HandshakeFailure = handshakeFailure
