module github.com/asnowfix/home-automation/myhome/mqtt

go 1.26.0

toolchain go1.26.12

require (
	github.com/asnowfix/home-automation/internal/global v0.0.0-00010101000000-000000000000
	github.com/asnowfix/home-automation/internal/myhome/net v0.0.0-20260713141241-6bc3b69c6509
	github.com/asnowfix/home-automation/myhome/ctl/options v0.0.0-20260713141241-6bc3b69c6509
	github.com/eclipse/paho.mqtt.golang v1.5.2
	github.com/go-logr/logr v1.4.4
	github.com/go-viper/mapstructure/v2 v2.5.0
	github.com/grandcat/zeroconf v1.0.0
	github.com/mochi-mqtt/server/v2 v2.7.9
	github.com/spf13/viper v1.21.0
)

require (
	github.com/asnowfix/home-automation/pkg/shelly/types v0.0.0-20260713141241-6bc3b69c6509 // indirect
	github.com/asnowfix/home-automation/pkg/version v0.0.0-20260713141241-6bc3b69c6509 // indirect
	github.com/cenkalti/backoff v2.2.1+incompatible // indirect
	github.com/fsnotify/fsnotify v1.10.1 // indirect
	github.com/google/go-cmp v0.7.0 // indirect
	github.com/inconshreveable/mousetrap v1.1.0 // indirect
	github.com/jackpal/gateway v1.2.2 // indirect
	github.com/miekg/dns v1.1.74 // indirect
	github.com/pelletier/go-toml/v2 v2.4.3 // indirect
	github.com/pion/logging v0.2.4 // indirect
	github.com/pion/mdns/v2 v2.2.2 // indirect
	github.com/sagikazarmark/locafero v0.12.0 // indirect
	github.com/spf13/afero v1.16.1 // indirect
	github.com/spf13/cast v1.10.0 // indirect
	github.com/spf13/cobra v1.10.2 // indirect
	github.com/spf13/pflag v1.1.0 // indirect
	github.com/subosito/gotenv v1.6.0 // indirect
	go.yaml.in/yaml/v2 v2.4.5 // indirect
	go.yaml.in/yaml/v3 v3.0.6 // indirect
	golang.org/x/text v0.45.0 // indirect
	sigs.k8s.io/yaml v1.6.0 // indirect
)

require (
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/dgraph-io/ristretto v0.2.0
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/gorilla/websocket v1.5.3 // indirect
	github.com/pkg/errors v0.9.1 // indirect
	github.com/rs/xid v1.6.0 // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
)

replace github.com/asnowfix/home-automation/internal/global => ../../internal/global
