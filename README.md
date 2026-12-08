# Prometheus Exporter for the MB8600 Modem

This is a prometheus exporter written with the intention of exporting metrics for a Motorola MB8600 device.

My device, as configured by the CableTown ISP service, has SNMP disabled. With SNMP disabled, I wanted another route to be able to collect these metrics.

## Build it

The exporter can build with the common `go get`, `go build`, or `go install` usages.

To explicitly pull and build from its GitHub repository:

``` bash
git clone https://github.com/thomasbarton/prometheus-motorola-exporter
cd prometheus-motorola-exporter
go build ./cmd/prometheus-moto-exporter
```

Or install it straight from the module:

``` bash
go install github.com/thomasbarton/prometheus-motorola-exporter/cmd/prometheus-moto-exporter@latest
```

Then either call the tool at its path or put it in your `$PATH`.

## Using it

Given an address for the device, which by default is `192.168.100.1`, a fully constructed "endpoint" URL looks like `http://192.168.100.1/HNAP1/`.
Some modem firmware only serves HNAP over TLS; if yours does, pass `--endpoint https://192.168.100.1/HNAP1/` (the modem's self-signed certificate is accepted).
This endpoint provides the [HNAP](https://en.wikipedia.org/wiki/Home_Network_Administration_Protocol) SOAP service on the device.
The exporter uses this SOAP service to fetch metrics for each channel, up and downstreams, and other bits of metadata related to the operation of the device.
Because this device is a dedicated _modem_, you may have your device behind a handy router with a firewall that's configured to block all LAN traffic to the device.
`prometheus-moto-exporter` is written in Go and is generally able to be compiled for these hosts - for instance, I have this running on a FreeBSD host that is the only host on the network with access to the modem.
If you want to expose these metrics to your prometheus scraper, then adjust the `--bind` address to meet your needs.

``` bash
prometheus-moto-exporter --help

Exporter for Motorola modems equipped with HNAP

Usage:
  prometheus-moto-exporter [flags]
  prometheus-moto-exporter [command]

Available Commands:
  check       Run a check run against the configured endpoint
  completion  Generate the autocompletion script for the specified shell
  help        Help about any command

Flags:
      --bind string              http server bind address (default "127.0.0.1:9731")
      --debug[=true|false]       enable debug logging
      --endpoint string          modem HNAP endpoint (default "http://192.168.100.1/HNAP1/")
      --event-log[=true|false]   request the modem's event log with every collection and log its new entries (default true)
  -h, --help[=true|false]        help for prometheus-moto-exporter
      --interval duration        how often to login and collect metrics from the modem (default 30s)
      --max-backoff duration     after failed collections, double the wait per failure in a row up to this; 0 retries every interval
      --password string          modem HNAP password (default "motorola")
      --username string          modem HNAP username (default "admin")
  -v, --version[=true|false]     version for prometheus-moto-exporter

Use "prometheus-moto-exporter [command] --help" for more information about a command.
```

Every collection logs in to the modem again, and some modems (the MB8600 and MB8611 at least) lock the admin account after too many logins in a short window.
Unless you need sub-minute data, set `--interval` to something like `15m`.
Scraping `/metrics` doesn't trigger a login; it serves what the last collection got.

### Collection results and backoff

When a collection fails, `/metrics` drops the channel and device series until
one succeeds, so graphs show a gap rather than the last values. The
`moto_collection_*` metrics stay:
`moto_collection_last_success_timestamp_seconds` says when the modem last
answered, and `moto_collection_attempts_total{result}` (`success`,
`login_failed`, `gather_failed`) counts the outcomes.
`moto_device_uptime_seconds` drops when the modem reboots.

`--max-backoff 30m` doubles the wait after each failure in a row, up to 30
minutes, instead of retrying every `--interval`. `--event-log=false` stops
requesting the modem's event log. While it's on, each entry that wasn't
there at the last collection is logged as `modem event`, so every entry
at the first collection after a start.
`moto_collection_interval_seconds` and `moto_collection_max_backoff_seconds`
export the two settings, the second as 0 when backoff is off.
`moto_collection_next_timestamp_seconds` is when the next collection starts,
so `moto_collection_next_timestamp_seconds - time()` is the wait left.

Each of the three requests in a collection (`challenge`, `login`, `data`) logs
a `modem request` line with how long each step took: `connect_ms`, `tls_ms`,
`wait_ms` (request sent to first byte back), `took_ms`, and `bytes`. A failed
one logs `modem request failed` with `stuck_at`, the step that didn't finish:
`connect` (no TCP connection), `tls`, `send`, `wait` (the modem got the
request but never answered) or `read`.

## See it - `/metrics`

The metrics exported by the server will look a lot like this:

``` text
# HELP moto_collection_seconds time taken to perform collection from device in seconds
# TYPE moto_collection_seconds histogram
moto_collection_seconds_bucket{le="1"} 0
moto_collection_seconds_bucket{le="5"} 0
moto_collection_seconds_bucket{le="10"} 70
moto_collection_seconds_bucket{le="15"} 70
moto_collection_seconds_bucket{le="30"} 70
moto_collection_seconds_bucket{le="45"} 70
moto_collection_seconds_bucket{le="60"} 70
moto_collection_seconds_bucket{le="+Inf"} 70
moto_collection_seconds_sum 619.4129969439999
moto_collection_seconds_count 70
# HELP moto_device_connected_status 1 if the modem reports itself online, else 0
# TYPE moto_device_connected_status gauge
moto_device_connected_status{serial="4321-MB8600-1234"} 1
# HELP moto_device_hardware_info the modem's serial number and versions, as labels; always 1
# TYPE moto_device_hardware_info gauge
moto_device_hardware_info{boot_file="d11_m_mb8600_some_service.cm",customer_version="Prod_18.2_d31",hardware_version="V1.0",serial="4321-MB8600-1234",software_version="8600-18.2.17",spec_version="DOCSIS 3.1"} 1
# HELP moto_downstream_channel_corrected_total corrected symbols
# TYPE moto_downstream_channel_corrected_total gauge
moto_downstream_channel_corrected_total{channel="1",channel_id="33",modulation="QAM256"} 50712
...
moto_downstream_channel_corrected_total{channel="7",channel_id="10",modulation="QAM256"} 84043
moto_downstream_channel_corrected_total{channel="8",channel_id="11",modulation="QAM256"} 2702
moto_downstream_channel_corrected_total{channel="9",channel_id="12",modulation="QAM256"} 1239
# HELP moto_downstream_channel_frequency channel frequency in Hz
# TYPE moto_downstream_channel_frequency gauge
moto_downstream_channel_frequency{channel="1",channel_id="33",modulation="QAM256"} 6.63e+08
...
moto_downstream_channel_frequency{channel="8",channel_id="11",modulation="QAM256"} 5.25e+08
moto_downstream_channel_frequency{channel="9",channel_id="12",modulation="QAM256"} 5.31e+08
# HELP moto_downstream_channel_locked channel locked status
# TYPE moto_downstream_channel_locked gauge
moto_downstream_channel_locked{channel="1",channel_id="33",modulation="QAM256"} 1
...
moto_downstream_channel_locked{channel="8",channel_id="11",modulation="QAM256"} 1
moto_downstream_channel_locked{channel="9",channel_id="12",modulation="QAM256"} 1
# HELP moto_downstream_channel_power_dbmv channel power level in dBmV
# TYPE moto_downstream_channel_power_dbmv gauge
moto_downstream_channel_power_dbmv{channel="1",channel_id="33",modulation="QAM256"} -9.3
...
moto_downstream_channel_power_dbmv{channel="8",channel_id="11",modulation="QAM256"} -9.8
moto_downstream_channel_power_dbmv{channel="9",channel_id="12",modulation="QAM256"} -10.2
# HELP moto_downstream_channel_signal_noise_ratio signal to noise ratio measured in dB
# TYPE moto_downstream_channel_signal_noise_ratio gauge
moto_downstream_channel_signal_noise_ratio{channel="1",channel_id="33",modulation="QAM256"} 39.7
...
moto_downstream_channel_signal_noise_ratio{channel="31",channel_id="35",modulation="QAM256"} 39.4
moto_downstream_channel_signal_noise_ratio{channel="32",channel_id="36",modulation="QAM256"} 39.3
moto_downstream_channel_signal_noise_ratio{channel="33",channel_id="159",modulation="OFDM PLC"} 21.5
# HELP moto_downstream_channel_uncorrected_total uncorrected symbols
# TYPE moto_downstream_channel_uncorrected_total gauge
moto_downstream_channel_uncorrected_total{channel="1",channel_id="33",modulation="QAM256"} 18995
moto_downstream_channel_uncorrected_total{channel="10",channel_id="13",modulation="QAM256"} 9.136921e+06
...
moto_downstream_channel_uncorrected_total{channel="8",channel_id="11",modulation="QAM256"} 8957
moto_downstream_channel_uncorrected_total{channel="9",channel_id="12",modulation="QAM256"} 5313
# HELP moto_upstream_channel_frequency channel frequency in Hz
# TYPE moto_upstream_channel_frequency gauge
moto_upstream_channel_frequency{channel="1",channel_id="1",modulation="SC-QAM"} 1.73e+07
moto_upstream_channel_frequency{channel="2",channel_id="2",modulation="SC-QAM"} 2.37e+07
moto_upstream_channel_frequency{channel="3",channel_id="3",modulation="SC-QAM"} 3.01e+07
moto_upstream_channel_frequency{channel="4",channel_id="4",modulation="SC-QAM"} 3.65e+07
# HELP moto_upstream_channel_locked channel locked status
# TYPE moto_upstream_channel_locked gauge
moto_upstream_channel_locked{channel="1",channel_id="1",modulation="SC-QAM"} 1
moto_upstream_channel_locked{channel="2",channel_id="2",modulation="SC-QAM"} 1
moto_upstream_channel_locked{channel="3",channel_id="3",modulation="SC-QAM"} 1
moto_upstream_channel_locked{channel="4",channel_id="4",modulation="SC-QAM"} 1
# HELP moto_upstream_channel_power_dbmv channel power level in dBmV
# TYPE moto_upstream_channel_power_dbmv gauge
moto_upstream_channel_power_dbmv{channel="1",channel_id="1",modulation="SC-QAM"} 52.8
moto_upstream_channel_power_dbmv{channel="2",channel_id="2",modulation="SC-QAM"} 52.3
moto_upstream_channel_power_dbmv{channel="3",channel_id="3",modulation="SC-QAM"} 52.8
moto_upstream_channel_power_dbmv{channel="4",channel_id="4",modulation="SC-QAM"} 51.8
# HELP moto_upstream_channel_symbol_rate instantaneous symbols per second rate
# TYPE moto_upstream_channel_symbol_rate gauge
moto_upstream_channel_symbol_rate{channel="1",channel_id="1",modulation="SC-QAM"} 5.12e+06
moto_upstream_channel_symbol_rate{channel="2",channel_id="2",modulation="SC-QAM"} 5.12e+06
moto_upstream_channel_symbol_rate{channel="3",channel_id="3",modulation="SC-QAM"} 5.12e+06
moto_upstream_channel_symbol_rate{channel="4",channel_id="4",modulation="SC-QAM"} 5.12e+06
```

### What works

I'm not 100% what devices will and won't work with this - you may find that it works with your model modem, or it may not.
Contributions are welcome, however please bias towards cutting an issue to discuss changes before.

#### Check

Test if your modem has HNAP by running the `check` subcommand.
The command will print out a single pass of metrics collected to perform the check.

``` bash
prometheus-moto-exporter check --endpoint "$myModem/HNAP1/"
```

## Run it in Docker

``` bash
docker build -t moto-exporter .
docker run -d -p 9731:9731 moto-exporter --password "$MODEM_PASSWORD" --interval 15m
```

The image's entrypoint already passes `--bind 0.0.0.0:9731`, and anything after the image name is appended as extra flags.
To run `check` in a container, replace the entrypoint so `--bind` isn't passed to it:

``` bash
docker run --rm --entrypoint /go/bin/prometheus-moto-exporter moto-exporter check --password "$MODEM_PASSWORD"
```

## Deployment guides

- [QNAP-README.md](QNAP-README.md) - building and running under QNAP Container Station, including cross-building for `linux/amd64` and importing the image without a registry.
- [HA-README.md](HA-README.md) - consuming `/metrics` from Home Assistant via the `rest:` sensor platform, including a generator script for producing a full per-channel sensor set.
