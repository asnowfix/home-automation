module github.com/asnowfix/home-automation/myhome/attendance

go 1.25.0

require (
	github.com/asnowfix/home-automation/pkg/ubus v0.0.0-00010101000000-000000000000
	github.com/go-logr/logr v1.4.3
)

require github.com/gosnmp/gosnmp v1.47.0

replace github.com/asnowfix/home-automation/pkg/ubus => ../../pkg/ubus
