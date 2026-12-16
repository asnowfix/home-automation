module github.com/asnowfix/home-automation/myhome/attendance

go 1.26.0

require (
	github.com/asnowfix/home-automation/pkg/ubus v0.0.0-00010101000000-000000000000
	github.com/go-logr/logr v1.4.4
)

require github.com/gosnmp/gosnmp v1.47.0

require go.yaml.in/yaml/v3 v3.0.6 // indirect

replace github.com/asnowfix/home-automation/pkg/ubus => ../../pkg/ubus
