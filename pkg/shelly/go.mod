module github.com/asnowfix/home-automation/pkg/shelly

go 1.26.0

toolchain go1.26.12

require (
	github.com/asnowfix/home-automation/pkg/devices v0.0.0-00010101000000-000000000000
	github.com/dop251/goja v0.0.0-20261216192833-0377b74bf6f1
	github.com/go-logr/logr v1.4.4
	github.com/gorilla/schema v1.4.1
	github.com/grandcat/zeroconf v1.0.0
	github.com/tdewolff/minify/v2 v2.25.0
	golang.org/x/exp v0.0.0-20261216152054-b7a3c825e62f
)

require (
	github.com/cenkalti/backoff v2.2.1+incompatible // indirect
	github.com/dlclark/regexp2/v2 v2.14.0 // indirect
	github.com/go-sourcemap/sourcemap v2.1.4+incompatible // indirect
	github.com/google/pprof v0.0.0-20261213200306-ca7c90aa472b // indirect
	github.com/miekg/dns v1.1.74 // indirect
	github.com/tdewolff/parse/v2 v2.25.0 // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)

replace github.com/asnowfix/home-automation/pkg/devices => ../../pkg/devices
