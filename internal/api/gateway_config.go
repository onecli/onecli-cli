package api

// GatewayConfig is what a command run through the gateway is given: the
// variables to set and the gateway's certificate.
type GatewayConfig struct {
	Env           map[string]string
	CACertificate string
}
