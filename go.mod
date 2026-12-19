module github.com/asnowfix/home-automation

go 1.26.0

toolchain go1.26.12

require (
	github.com/asnowfix/home-automation/pkg/beem v0.0.0-00010101000000-000000000000
	github.com/asnowfix/home-automation/pkg/devices v0.0.0-00010101000000-000000000000
	github.com/asnowfix/home-automation/pkg/roomba v0.0.0-00010101000000-000000000000
	github.com/asnowfix/home-automation/pkg/sfr v0.0.0-00010101000000-000000000000
	github.com/asnowfix/home-automation/pkg/shelly v0.0.0-00010101000000-000000000000
	github.com/asnowfix/home-automation/pkg/tapo v0.0.0-00010101000000-000000000000
	github.com/asnowfix/home-automation/pkg/ubus v0.0.0-00010101000000-000000000000
	github.com/dgraph-io/ristretto v0.2.0
	github.com/dop251/goja v0.0.0-20261216192833-0377b74bf6f1
	github.com/eclipse/paho.mqtt.golang v1.5.2
	github.com/go-logr/logr v1.4.4
	github.com/go-logr/zerologr v1.2.3
	github.com/go-viper/mapstructure/v2 v2.5.0
	github.com/gosnmp/gosnmp v1.47.0
	github.com/grandcat/zeroconf v1.0.0
	github.com/jackpal/gateway v1.2.2
	github.com/jmoiron/sqlx v1.4.0
	github.com/kardianos/service v1.3.0
	github.com/mark3labs/mcp-go v1.10.0
	github.com/mattn/go-isatty v0.0.24
	github.com/mochi-mqtt/server/v2 v2.7.9
	github.com/pion/mdns/v2 v2.2.2
	github.com/rs/zerolog v1.35.1
	github.com/spf13/cobra v1.10.2
	github.com/spf13/viper v1.21.0
	go.yaml.in/yaml/v3 v3.0.6
	golang.org/x/net v0.65.0
	golang.org/x/sync v0.25.0
	golang.org/x/sys v0.51.0
	google.golang.org/api v0.319.0
	gopkg.in/natefinch/lumberjack.v2 v2.2.1
	gopkg.in/yaml.v3 v3.0.1
	modernc.org/sqlite v1.64.0
	sigs.k8s.io/yaml v1.6.0
)

require (
	cloud.google.com/go/auth v0.24.7 // indirect
	cloud.google.com/go/auth/oauth2adapt v0.3.1 // indirect
	cloud.google.com/go/compute/metadata v0.10.0 // indirect
	github.com/cenkalti/backoff v2.2.1+incompatible // indirect
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/dlclark/regexp2/v2 v2.14.0 // indirect
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/felixge/httpsnoop v1.1.0 // indirect
	github.com/fsnotify/fsnotify v1.10.1 // indirect
	github.com/go-logr/stdr v1.2.2 // indirect
	github.com/go-sourcemap/sourcemap v2.1.4+incompatible // indirect
	github.com/google/jsonschema-go v0.4.2 // indirect
	github.com/google/pprof v0.0.0-20261213200306-ca7c90aa472b // indirect
	github.com/google/s2a-go v0.1.11 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/googleapis/enterprise-certificate-proxy v0.3.26 // indirect
	github.com/googleapis/gax-go/v2 v2.27.1 // indirect
	github.com/gorilla/schema v1.4.1 // indirect
	github.com/gorilla/websocket v1.5.3 // indirect
	github.com/inconshreveable/mousetrap v1.1.0 // indirect
	github.com/j-iot/tapo-go v0.0.0-20210626000425-49dce7306511 // indirect
	github.com/mattn/go-colorable v0.1.16 // indirect
	github.com/mergermarket/go-pkcs7 v0.0.0-20170926155232-153b18ea13c9 // indirect
	github.com/miekg/dns v1.1.74 // indirect
	github.com/ncruces/go-strftime v1.2.1 // indirect
	github.com/pelletier/go-toml/v2 v2.4.3 // indirect
	github.com/pion/logging v0.2.4 // indirect
	github.com/pkg/errors v0.9.1 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	github.com/rs/xid v1.6.0 // indirect
	github.com/sagikazarmark/locafero v0.12.0 // indirect
	github.com/santhosh-tekuri/jsonschema/v6 v6.0.2 // indirect
	github.com/spf13/afero v1.16.1 // indirect
	github.com/spf13/cast v1.10.0 // indirect
	github.com/spf13/pflag v1.1.0 // indirect
	github.com/subosito/gotenv v1.6.0 // indirect
	github.com/tdewolff/minify/v2 v2.25.0 // indirect
	github.com/tdewolff/parse/v2 v2.25.0 // indirect
	github.com/yosida95/uritemplate/v3 v3.0.2 // indirect
	go.opentelemetry.io/auto/sdk v1.2.2 // indirect
	go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp v0.72.0 // indirect
	go.opentelemetry.io/otel v1.48.0 // indirect
	go.opentelemetry.io/otel/log v1.48.0 // indirect
	go.opentelemetry.io/otel/metric v1.48.0 // indirect
	go.opentelemetry.io/otel/sdk/metric v1.48.0 // indirect
	go.opentelemetry.io/otel/trace v1.48.0 // indirect
	go.yaml.in/yaml/v2 v2.4.5 // indirect
	golang.org/x/crypto v0.62.0 // indirect
	golang.org/x/exp v0.0.0-20261216152054-b7a3c825e62f // indirect
	golang.org/x/oauth2 v0.38.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	golang.org/x/time v0.16.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20261208174415-ec42e8b014cb // indirect
	google.golang.org/grpc v1.86.0 // indirect
	google.golang.org/protobuf v1.36.12 // indirect
	modernc.org/libc v1.83.2 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.13.2 // indirect
)

replace (
	github.com/asnowfix/home-automation/pkg/beem => ./pkg/beem
	github.com/asnowfix/home-automation/pkg/devices => ./pkg/devices
	github.com/asnowfix/home-automation/pkg/roomba => ./pkg/roomba
	github.com/asnowfix/home-automation/pkg/sfr => ./pkg/sfr
	github.com/asnowfix/home-automation/pkg/shelly => ./pkg/shelly
	github.com/asnowfix/home-automation/pkg/tapo => ./pkg/tapo
	github.com/asnowfix/home-automation/pkg/ubus => ./pkg/ubus
)
