module github.com/asnowfix/home-automation

go 1.26.0

require (
	github.com/asnowfix/home-automation/hlog v0.0.0-20260714105922-3929eb070393
	github.com/asnowfix/home-automation/internal/myhome v0.0.0-00010101000000-000000000000
	github.com/asnowfix/home-automation/internal/myip v0.0.0-20260402201030-0ed25e95389f
	github.com/asnowfix/home-automation/internal/myzone v0.0.0-20260402201030-0ed25e95389f
	github.com/asnowfix/home-automation/myhome/ctl/options v0.0.0-20260714105922-3929eb070393
	github.com/asnowfix/home-automation/myhome/devices/impl v0.0.0-00010101000000-000000000000
	github.com/asnowfix/home-automation/myhome/electricity v0.0.0-00010101000000-000000000000
	github.com/asnowfix/home-automation/myhome/events v0.0.0-00010101000000-000000000000
	github.com/asnowfix/home-automation/myhome/ical v0.0.0-00010101000000-000000000000
	github.com/asnowfix/home-automation/myhome/rooms v0.0.0-00010101000000-000000000000
	github.com/asnowfix/home-automation/myhome/weather v0.0.0-00010101000000-000000000000
	github.com/asnowfix/home-automation/pkg/shelly v0.0.0-20260509071421-c58ef52aafe2
	github.com/asnowfix/home-automation/pkg/shelly/kvs v0.0.0-20260714105922-3929eb070393
	github.com/asnowfix/home-automation/pkg/shelly/types v0.0.0-20260714105922-3929eb070393
	github.com/go-logr/logr v1.4.4
	github.com/spf13/cobra v1.10.2
	github.com/spf13/viper v1.21.0
)

replace github.com/asnowfix/home-automation/hlog => ./hlog

replace github.com/asnowfix/home-automation/myhome/ctl/options => ./myhome/ctl/options

replace github.com/asnowfix/home-automation/myhome/electricity => ./myhome/electricity

replace github.com/asnowfix/home-automation/myhome/ical => ./myhome/ical

replace github.com/asnowfix/home-automation/myhome/weather => ./myhome/weather

replace github.com/asnowfix/home-automation/myhome/rooms => ./myhome/rooms

replace github.com/asnowfix/home-automation/myhome/events => ./myhome/events

replace github.com/asnowfix/home-automation/myhome/devices/impl => ./myhome/devices/impl

replace github.com/asnowfix/home-automation/internal/global => ./internal/global

replace github.com/asnowfix/home-automation/internal/myhome => ./internal/myhome

replace github.com/asnowfix/home-automation/internal/myip => ./internal/myip

replace github.com/asnowfix/home-automation/internal/myzone => ./internal/myzone

replace github.com/asnowfix/home-automation/internal/shelly/scripts => ./internal/shelly/scripts

replace github.com/asnowfix/home-automation/pkg/shelly => ./pkg/shelly

replace github.com/asnowfix/home-automation/pkg/shelly/gen1 => ./pkg/shelly/gen1

replace github.com/asnowfix/home-automation/pkg/shelly/types => ./pkg/shelly/types

replace github.com/asnowfix/home-automation/pkg/shelly/kvs => ./pkg/shelly/kvs

replace github.com/asnowfix/home-automation/pkg/shelly/sswitch => ./pkg/shelly/sswitch

replace github.com/asnowfix/home-automation/pkg/shelly/shttp => ./pkg/shelly/shttp

require (
	cloud.google.com/go/auth v0.24.7 // indirect
	cloud.google.com/go/auth/oauth2adapt v0.3.1 // indirect
	cloud.google.com/go/compute v1.59.0 // indirect
	cloud.google.com/go/compute/metadata v0.10.0 // indirect
	github.com/asnowfix/home-automation/internal/shelly/scripts v0.0.0-20260714105922-3929eb070393 // indirect
	github.com/asnowfix/home-automation/pkg/shelly/shttp v0.0.0-20260714105922-3929eb070393 // indirect
	github.com/asnowfix/home-automation/pkg/shelly/sswitch v0.0.0-20260714105922-3929eb070393 // indirect
	github.com/cenkalti/backoff v2.2.1+incompatible // indirect
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/dgraph-io/ristretto v0.2.0 // indirect
	github.com/dlclark/regexp2/v2 v2.14.0 // indirect
	github.com/dop251/goja v0.0.0-20261216192833-0377b74bf6f1 // indirect
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/eclipse/paho.mqtt.golang v1.5.2 // indirect
	github.com/felixge/httpsnoop v1.1.0 // indirect
	github.com/fsnotify/fsnotify v1.10.1 // indirect
	github.com/go-logr/stdr v1.2.2 // indirect
	github.com/go-logr/zerologr v1.2.3 // indirect
	github.com/go-sourcemap/sourcemap v2.1.4+incompatible // indirect
	github.com/go-viper/mapstructure/v2 v2.5.0 // indirect
	github.com/golang/groupcache v0.0.0-20241129210726-2c02b8208cf8 // indirect
	github.com/golang/protobuf v1.5.4 // indirect
	github.com/google/pprof v0.0.0-20261213200306-ca7c90aa472b // indirect
	github.com/google/s2a-go v0.1.11 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/googleapis/enterprise-certificate-proxy v0.3.26 // indirect
	github.com/googleapis/gax-go/v2 v2.27.1 // indirect
	github.com/gorilla/schema v1.4.1 // indirect
	github.com/gorilla/websocket v1.5.3 // indirect
	github.com/gosnmp/gosnmp v1.47.0 // indirect
	github.com/grandcat/zeroconf v1.0.0 // indirect
	github.com/inconshreveable/mousetrap v1.1.0 // indirect
	github.com/j-iot/tapo-go v0.0.0-20210626000425-49dce7306511 // indirect
	github.com/jackpal/gateway v1.2.2 // indirect
	github.com/jmoiron/sqlx v1.4.0 // indirect
	github.com/kardianos/service v1.3.0 // indirect
	github.com/mattn/go-colorable v0.1.16 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/mergermarket/go-pkcs7 v0.0.0-20170926155232-153b18ea13c9 // indirect
	github.com/miekg/dns v1.1.74 // indirect
	github.com/mochi-mqtt/server/v2 v2.7.9 // indirect
	github.com/ncruces/go-strftime v1.2.1 // indirect
	github.com/pelletier/go-toml/v2 v2.4.3 // indirect
	github.com/pion/logging v0.2.4 // indirect
	github.com/pion/mdns/v2 v2.2.2 // indirect
	github.com/pkg/errors v0.9.1 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	github.com/rs/xid v1.6.0 // indirect
	github.com/rs/zerolog v1.35.1 // indirect
	github.com/sagikazarmark/locafero v0.12.0 // indirect
	github.com/sourcegraph/conc v0.3.1-0.20240121214520-5f936abd7ae8 // indirect
	github.com/spf13/afero v1.16.1 // indirect
	github.com/spf13/cast v1.10.0 // indirect
	github.com/spf13/pflag v1.1.0 // indirect
	github.com/subosito/gotenv v1.6.0 // indirect
	github.com/tdewolff/minify/v2 v2.25.0 // indirect
	github.com/tdewolff/parse/v2 v2.25.0 // indirect
	go.opencensus.io v0.24.0 // indirect
	go.opentelemetry.io/auto/sdk v1.2.2 // indirect
	go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp v0.72.0 // indirect
	go.opentelemetry.io/otel v1.48.0 // indirect
	go.opentelemetry.io/otel/metric v1.48.0 // indirect
	go.opentelemetry.io/otel/trace v1.48.0 // indirect
	go.yaml.in/yaml/v2 v2.4.5 // indirect
	go.yaml.in/yaml/v3 v3.0.6 // indirect
	golang.org/x/crypto v0.61.0 // indirect
	golang.org/x/exp v0.0.0-20261216152054-b7a3c825e62f // indirect
	golang.org/x/mod v0.44.0 // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/oauth2 v0.38.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	golang.org/x/tools v0.54.0 // indirect
	google.golang.org/api v0.319.0 // indirect
	google.golang.org/appengine v1.6.8 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20261208174415-ec42e8b014cb // indirect
	google.golang.org/grpc v1.86.0 // indirect
	google.golang.org/protobuf v1.36.12 // indirect
	gopkg.in/natefinch/lumberjack.v2 v2.2.1 // indirect
	gopkg.in/yaml.v2 v2.4.0 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
	modernc.org/libc v1.83.2 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.13.2 // indirect
	modernc.org/sqlite v1.64.0 // indirect
	sigs.k8s.io/yaml v1.6.0 // indirect
)
