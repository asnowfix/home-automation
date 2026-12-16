module github.com/asnowfix/home-automation/myhome/notice

go 1.26.0

require (
	github.com/asnowfix/home-automation/myhome/events v0.0.0-00010101000000-000000000000
	github.com/asnowfix/home-automation/myhome/notify v0.0.0-00010101000000-000000000000
	github.com/go-logr/logr v1.4.4
)

require (
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/jmoiron/sqlx v1.4.0 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/ncruces/go-strftime v1.2.1 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	golang.org/x/mod v0.44.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	modernc.org/libc v1.83.2 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.13.2 // indirect
	modernc.org/sqlite v1.64.0 // indirect
)

replace github.com/asnowfix/home-automation/myhome/events => ../events

replace github.com/asnowfix/home-automation/myhome/notify => ../notify
