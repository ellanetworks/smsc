# Observability

Ella SMSC supports four observability pillars: Metrics, Logs, Traces, and Profiles.

## Metrics

Ella SMSC exposes Prometheus metrics at [`GET /api/v1/metrics`](https://docs.ellanetworks.com/smsc/reference/api/metrics/index.md).

| Metric                                          | Type                    | Description                                                                                                                                                                                                                                                                                                             |
| ----------------------------------------------- | ----------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `ellasmsc_build_info`                           | Gauge                   | Always 1. The version and revision of the running build are in its labels.                                                                                                                                                                                                                                              |
| `ellasmsc_messages_received_total`              | Counter                 | Short messages received, one per part, by origin (`mobile`, `api`, `smpp`) and result (`accepted`, `rejected`, `error`, and `throttled` for `smpp`). One per `submit_sm` for `smpp`, `throttled` when the [inbound window](https://docs.ellanetworks.com/smsc/reference/smpp/index.md) is full.                         |
| `ellasmsc_messages_completed_total`             | Counter                 | Short messages and status reports that reached a final status, by type (`message`, `status_report`) and status (`delivered`, `failed`, `expired`, and `replaced` for a message).                                                                                                                                        |
| `ellasmsc_messages_purged_total`                | Counter                 | Short messages deleted once their [retention](https://docs.ellanetworks.com/smsc/reference/api/retention/index.md) passed, with their status reports and delivery attempts.                                                                                                                                             |
| `ellasmsc_messages_pending`                     | Gauge                   | Short messages and status reports waiting for delivery, by type and state: `due`, to be delivered now or being delivered; `waiting`, for a retry or for the phone to be reachable. Exported by the leader only.                                                                                                         |
| `ellasmsc_message_delivery_duration_seconds`    | Histogram               | Time from submission to delivery of the short messages delivered, the time the phone was unreachable included.                                                                                                                                                                                                          |
| `ellasmsc_hss_peers`                            | Gauge                   | Open peers that serve S6c in the operator's realm: HSSs, or agents in front of them. At 0, messages to phones wait.                                                                                                                                                                                                     |
| `ellasmsc_peer_requests_total`                  | Counter                 | Requests to the HSS and to the MMEs, SMSFs and IP-SM-GWs, by interface (`s6c`, `sgd`) and result (`success`, `failure`, `absent_user`, `error`, `timeout`).                                                                                                                                                             |
| `ellasmsc_peer_request_duration_seconds`        | Histogram               | Duration of requests to the HSS and to the MMEs, SMSFs and IP-SM-GWs, by interface.                                                                                                                                                                                                                                     |
| `ellasmsc_smpp_sessions`                        | Gauge                   | Bound SMPP sessions, by bind type (`transmitter`, `receiver`, `transceiver`).                                                                                                                                                                                                                                           |
| `ellasmsc_smpp_binds_total`                     | Counter                 | SMPP bind attempts, by result (`accepted`, `rejected`).                                                                                                                                                                                                                                                                 |
| `ellasmsc_smpp_notifications_pending`           | Gauge                   | Delivery receipts, SIM answers and [routed messages](https://docs.ellanetworks.com/smsc/reference/smpp/#routed-messages) not yet sent to an ESME and not expired, by type (`receipt`, `sim_answer`, `mo`). A rise means no receiver of the ESME is bound, or it does not acknowledge them. Exported by the leader only. |
| `ellasmsc_smpp_notifications_sent_total`        | Counter                 | Delivery receipts, SIM answers and routed messages that reached a final outcome, by type (`receipt`, `sim_answer`, `mo`) and result (`acknowledged`, `rejected`, `expired`, `no_user_data`).                                                                                                                            |
| `ellasmsc_smpp_submit_duration_seconds`         | Histogram               | Time from a `submit_sm` read to its `submit_sm_resp` written.                                                                                                                                                                                                                                                           |
| `ellasmsc_smpp_deliver_attempts_total`          | Counter                 | Completed `deliver_sm` attempts, including retries, by type (`receipt`, `sim_answer`, `mo`) and result (`acknowledged`, `permanent_rejection` for `ESME_RX_P_APPN` and `ESME_RX_R_APPN`, `temporary_refusal` for any other error status, `timeout`, `generic_nack`, `session_closed`, `canceled`, `error`).             |
| `ellasmsc_smpp_deliver_duration_seconds`        | Histogram               | Time from the start of a `deliver_sm` attempt to a response or error, by notification type. Excludes queue wait, retry backoff, and storing the outcome.                                                                                                                                                                |
| `ellasmsc_emergency_texts_total`                | Counter                 | [Emergency texts](https://docs.ellanetworks.com/smsc/explanation/emergency_texts/index.md) that reached an outcome, by service and outcome (`delivered`, `bounced`, `failed`).                                                                                                                                          |
| `ellasmsc_emergency_bounce_backs_total`         | Counter                 | Emergency texts that could not be delivered, by service and reason (`no_esme`, `suspended`, `refused`, `timeout`).                                                                                                                                                                                                      |
| `ellasmsc_emergency_failovers_total`            | Counter                 | Emergency texts sent to the next ESME of their service, by service.                                                                                                                                                                                                                                                     |
| `ellasmsc_emergency_text_ack_duration_seconds`  | Histogram               | Time from the receipt of an emergency text to its acknowledgement by an ESME, by service.                                                                                                                                                                                                                               |
| `ellasmsc_emergency_service_available`          | Gauge                   | 1 when the emergency service is not suspended and one of its ESMEs has a receiver or transceiver session on a node of the cluster, by service.                                                                                                                                                                          |
| `ellasmsc_emergency_service_suspended`          | Gauge                   | 1 when the emergency service is suspended, by service.                                                                                                                                                                                                                                                                  |
| `ellasmsc_api_request_duration_seconds`         | Histogram               | Duration of API requests, by method, route (`/api/v1/messages/{id}`) and status code. Requests to `/api/v1/pprof/` and to no route are left out.                                                                                                                                                                        |
| `ellasmsc_oidc_logins_total`                    | Counter                 | Logins through the identity provider, by outcome: `success`, or a [login error](https://docs.ellanetworks.com/smsc/reference/api/auth/#errors).                                                                                                                                                                         |
| `ellasmsc_database_query_duration_seconds`      | Histogram               | Duration of database calls, the wait for the connection included.                                                                                                                                                                                                                                                       |
| `ellasmsc_database_query_errors_total`          | Counter                 | Failed database calls.                                                                                                                                                                                                                                                                                                  |
| `ellasmsc_database_storage_bytes`               | Gauge                   | Size of the database on disk, by file: `main`, `wal`.                                                                                                                                                                                                                                                                   |
| `ellasmsc_cluster_failure_tolerance`            | Gauge                   | Voters that can fail without stopping writes. Leader only.                                                                                                                                                                                                                                                              |
| `ellasmsc_cluster_foreign_peers`                | Gauge                   | Nodes behind `cluster.join` that are members of another cluster.                                                                                                                                                                                                                                                        |
| `ellasmsc_cluster_join_requests_total`          | Counter                 | Join and hello requests from other nodes, by result.                                                                                                                                                                                                                                                                    |
| `ellasmsc_ready_check`                          | Gauge                   | 1 when the readiness check passes, 0 when it fails, by check (`shutdown`, `member`, `initialized`, `diameter_label`, `drain`, `database`, `leader`, `encryption`).                                                                                                                                                      |
| `ellasmsc_encryption_node_locked`               | Gauge                   | 1 when this node cannot unlock its [encryption keys](https://docs.ellanetworks.com/smsc/explanation/encryption_at_rest/#locked-nodes).                                                                                                                                                                                  |
| `ellasmsc_encryption_key_available`             | Gauge                   | 1 when this node can use its configured encryption key. Checked every minute.                                                                                                                                                                                                                                           |
| `ellasmsc_encryption_undecryptable_reads_total` | Counter                 | Reads of message content that cannot be decrypted. The content is left out.                                                                                                                                                                                                                                             |
| `go_*`                                          | Gauge, Counter, Summary | Go runtime: goroutines, heap, garbage-collection pauses.                                                                                                                                                                                                                                                                |
| `process_*`                                     | Gauge, Counter          | Process: memory, CPU, open file descriptors, start time.                                                                                                                                                                                                                                                                |
| `raft_*`                                        | Gauge, Counter, Summary | [hashicorp/raft](https://github.com/hashicorp/raft) metrics. In a cluster only.                                                                                                                                                                                                                                         |

## Traces

Ella SMSC exports [OpenTelemetry](https://opentelemetry.io/) traces when `telemetry.enabled` is set in the [configuration file](https://docs.ellanetworks.com/smsc/reference/config_file/index.md).

| Property                          | Value                                               |
| --------------------------------- | --------------------------------------------------- |
| Export                            | OTLP over gRPC, without TLS                         |
| Sampling                          | Parent-based, always on for a trace the SMSC starts |
| Propagation                       | W3C Trace Context                                   |
| Delivery, SMPP and Diameter spans | No MSISDN, IMSI or message content                  |

### Spans

| Span                             | Kind           | Description                                                                                                                                                         |
| -------------------------------- | -------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `{method} {route}`               | Server         | A request to the API, except `/api/v1/livez`, `/api/v1/readyz`, `/api/v1/metrics` and `/api/v1/pprof/`. Links to the caller's `traceparent`.                        |
| `submit_sm`                      | Server         | A `submit_sm` from an ESME.                                                                                                                                         |
| `deliver {origin_host}`          | Consumer       | A delivery attempt of a short message or status report, named after the Diameter Origin-Host of the SMSC. A new trace, linked to the span that created the message. |
| `deliver_sm`                     | Client         | A delivery receipt or SIM answer to an ESME. A new trace, linked to the span that created the message.                                                              |
| `S6c/{command}`, `SGd/{command}` | Server, Client | A Diameter request.                                                                                                                                                 |

### Attributes

| Attribute                   | Span                    | Values                                                               |
| --------------------------- | ----------------------- | -------------------------------------------------------------------- |
| `ella.sms.delivery.outcome` | `deliver {origin_host}` | `delivered`, `failed`, `expired`, `replaced`, `retry`, `interrupted` |

## Profiles

Ella SMSC exposes the [net/http/pprof](https://pkg.go.dev/net/http/pprof) API at [`/api/v1/pprof/`](https://docs.ellanetworks.com/smsc/reference/api/pprof/index.md).

## Logs

Ella SMSC writes its logs to standard output, one JSON object per line, at the level of `logging.level` in the [configuration file](https://docs.ellanetworks.com/smsc/reference/config_file/index.md).

| Field         | Description                                                                              |
| ------------- | ---------------------------------------------------------------------------------------- |
| `ts`          | Time of the event.                                                                       |
| `level`       | `debug`, `info`, `warn` or `error`.                                                      |
| `msg`         | What happened.                                                                           |
| `trace_id`    | Trace ID of the span the event happened in, as 32 hex digits. Absent outside a span.     |
| `span_id`     | Span ID of the span the event happened in, as 16 hex digits. Absent outside a span.      |
| `trace_flags` | W3C trace flags of that span, as 2 hex digits: `01` when sampled. Absent outside a span. |

Other fields depend on the event.

### Audit events

Audit events are logs at level `info` with `msg` set to `audit event`.

| Field     | Description                                       |
| --------- | ------------------------------------------------- |
| `action`  | What was done, below.                             |
| `actor`   | Email of the user who did it. Empty when unknown. |
| `ip`      | Address the request came from.                    |
| `details` | What was done, in words.                          |

| Action                                                                             | Event                                                                                                                                                        |
| ---------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `initialize`                                                                       | The first user was created.                                                                                                                                  |
| `auth_login`                                                                       | A login with a password, successful or failed.                                                                                                               |
| `auth_oidc_login`                                                                  | A login through the identity provider, successful or failed. A callback with no login in progress is not audited.                                            |
| `auth_logout`                                                                      | A logout.                                                                                                                                                    |
| `user_authentication`                                                              | A request with an invalid access token or API token.                                                                                                         |
| `create_user`, `update_user`, `delete_user`                                        | A user was created, had its role changed, or was deleted.                                                                                                    |
| `update_user_password`, `delete_user_password`                                     | A user's password was set or removed.                                                                                                                        |
| `link_user_oidc`, `delete_user_oidc_link`                                          | A user was linked to, or unlinked from, an account at the identity provider.                                                                                 |
| `create_api_token`, `delete_api_token`                                             | An API token was created or deleted.                                                                                                                         |
| `create_esme`, `update_esme`, `delete_esme`                                        | An ESME was created, updated or deleted. An update lists the changed allowed networks and routes, before and after, and whether a password was set.          |
| `create_diameter_peer`, `update_diameter_peer`, `delete_diameter_peer`             | A Diameter peer was created, updated or deleted, with its host, addresses, port and routes, before and after for an update.                                  |
| `update_operator`, `update_delivery`, `update_retention`                           | The operator, delivery or retention settings were saved, with their values before and after.                                                                 |
| `update_oidc`                                                                      | The single sign-on settings were saved, with the names of the changed fields.                                                                                |
| `read_message_content`                                                             | The content of a message was read.                                                                                                                           |
| `create_emergency_service`, `update_emergency_service`, `delete_emergency_service` | An [emergency service](https://docs.ellanetworks.com/smsc/explanation/emergency_texts/index.md) was created, updated or deleted, with its numbers and ESMEs. |
| `suspend_emergency_service`, `resume_emergency_service`                            | An emergency service was suspended, with the reason, or resumed.                                                                                             |
| `read_emergency_texts`                                                             | Emergency text records were read, with their number.                                                                                                         |
| `backup`                                                                           | The database was backed up.                                                                                                                                  |
| `restore`                                                                          | A restore from a backup, successful or failed.                                                                                                               |
| `rotate_encryption_keys`                                                           | The encryption keys were rotated.                                                                                                                            |
| `create_join_token`                                                                | A cluster join token was created.                                                                                                                            |
| `join_cluster`                                                                     | This node joined a cluster.                                                                                                                                  |
| `update_member`, `remove_member`                                                   | A cluster member was renamed or removed.                                                                                                                     |

## Dashboards

Ella SMSC ships with a [Grafana](https://grafana.com/) dashboard. Import its JSON file from the repository.

### Overview

This dashboard uses Prometheus metrics to show the health of Ella SMSC on one screen: service status, message traffic, and performance.

Grafana dashboard for Overview.

- Data Sources: Prometheus
- Dashboard JSON: [observability/grafana/dashboards/overview.json](https://github.com/ellanetworks/smsc/blob/main/observability/grafana/dashboards/overview.json)

To import it, open **Dashboards > New > Import** in Grafana and upload the JSON file.
