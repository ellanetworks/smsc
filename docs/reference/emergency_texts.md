---
description: Reference for how Ella SMSC detects, routes, bounces back and records emergency texts.
---

# Emergency Texts

An emergency service receives the short messages that phones send to its numbers, and relays them to its ESMEs, bound over [SMPP](smpp.md). Services are managed with the [Emergency API](api/emergency.md) or the **Emergency** page of the UI. Without a service, a short message to `911`, `999` or `112` is an ordinary message.

## Service Fields

| Field | Values |
| ----- | ------ |
| Name | 1 to 63 lowercase letters, digits and inner hyphens. Unique. |
| AML | Whether the service takes [AML messages](#aml-messages). Default: no. |
| Numbers | 1 to 8 numbers of 1 to 20 digits. A number belongs to one AML service and one other service at most, and is in no [ESME route](smpp.md#routed-messages). |
| ESMEs | 0 to 8 ESMEs, in order of preference. An ESME that a service lists cannot be deleted, and its user cannot be deleted. |
| Deadline | 5 to 300 seconds. Default: 30. |
| Bounce-back | Enabled or not, never for an AML service; a text of one short message, 160 GSM 7-bit or 70 UCS-2 characters; a sender of 1 to 20 digits, or a name of 1 to 11 letters and digits. |
| Suspension | Time, user and reason, while the service is suspended. |

## Matching

A short message is an emergency text when all of these hold:

| Condition | Value |
| --------- | ----- |
| Sender | A phone, through an MME, SMSF or IP-SM-GW. |
| Type of number of the recipient (TS 23.040 §9.1.2.5) | Unknown, national, network specific, subscriber number or abbreviated. |
| Recipient as dialled, up to its first `#` | A number of a service. |

| Recipient | Type of number | Service with `911` |
| --------- | -------------- | ------------------ |
| `911` | Unknown | Matches |
| `911` | Abbreviated | Matches |
| `1911` | International | No |
| `9110` | Unknown | No |

An emergency text skips ESME routes, TP-Replace-Short-Message and the conversion to an international number. TP-Reject-Duplicates applies.

### AML Messages

An AML message (ETSI TS 103 625) is a short message whose user data, after any user data header, starts with `A"ML=`:

| Data coding | Detected |
| ----------- | -------- |
| GSM 7-bit | Text starting with `A"ML=`. |
| UCS-2 | Text starting with `A"ML=`. |
| 8-bit data | `A"ML=` as octets, or as GSM 7-bit packed in either byte order (§6.2.2). |

| Text | AML service on the number | Other service on the number | Service |
| ---- | ------------------------- | --------------------------- | ------- |
| AML message | Yes | Any | The AML service |
| AML message | No | Yes | The other service, never bounced back |
| Other | Any | Yes | The other service |
| Other | Yes | No | None: an ordinary message |

A short message to a service's number from the API or an ESME is refused: HTTP `400` from the [Messages API](api/messages.md), `ESME_RINVDSTADR` to `submit_sm`.

## Delivery to ESMEs

The text goes to the first ESME with a receiver or transceiver session on a node of the cluster, as a `deliver_sm` with the fields of a [routed message](smpp.md#routed-deliver_sm-fields), and `priority_flag` `3`.

| Event | Action |
| ----- | ------ |
| `deliver_sm_resp` with `ESME_ROK` | Closed as `delivered`. |
| `deliver_sm_resp` with `ESME_RTHROTTLED`, `ESME_RX_T_APPN` or `ESME_RSYSERR`, a timeout, a `generic_nack`, or an error | Sent again to the same ESME after 1, then 2 seconds. On the third failure, sent to the next ESME. |
| `deliver_sm_resp` with any other status, or a text that cannot be made a `deliver_sm` | Sent to the next ESME. |
| The session ends before the response | Sent again to a session of the same ESME. |
| The ESME has no receiver or transceiver session in the cluster | Sent to the next ESME within a second. |
| No next ESME | Closed with reason `refused`, or `no_esme` when no ESME is bound. |
| The deadline passes before an acknowledgement | Closed with reason `timeout`. |

The validity period of the text does not apply.

## Bounce-Back

A bounce-back is a short message from the service's bounce-back sender to the phone that sent the emergency text.

| Reason | When |
| ------ | ---- |
| `no_esme` | The service has no ESME, or none of its ESMEs is bound. |
| `suspended` | The service is suspended. |
| `refused` | Every ESME refused the text. |
| `timeout` | No ESME acknowledged the text before the deadline. |

A text that an ESME acknowledged, or an AML message, is not bounced back. A concatenated text gets one bounce-back for all its parts, for an hour from its first part. Without an enabled bounce-back, the text closes as `failed`.

A bounce-back, and a short message from an ESME that a service lists, are priority messages:

| Step | Priority message |
| ---- | ---------------- |
| Order | Delivered before the phone's other pending messages. |
| Send-Routing-Info-for-SM | SM-RP-PRI set in SRR-Flags (TS 29.338 §5.3.3.4). |
| Absent subscriber | Not held until the phone is reachable again. |
| Retries | After 10 seconds, 30 seconds, then the [delivery](api/delivery.md) retry intervals. |

## Records

Each emergency text has a record, which outlives the message. It is deleted when the emergency records [retention](api/retention.md) passes, 730 days by default.

| Field | Value |
| ----- | ----- |
| `id` | The record. |
| `message_id` | The emergency text, until its message retention passes. |
| `service` | The service's name, as at receipt. |
| `aml` | Whether the text was an AML message. |
| `imsi` | The phone's IMSI, when the MME, SMSF or IP-SM-GW sent it. |
| `from` | The phone's number. |
| `number` | The number dialled. |
| `received_at` | Time of receipt. |
| `esme` | `system_id` of the last ESME the text went to. |
| `failovers` | Times the text went to a next ESME. |
| `acknowledged_at` | Time an ESME acknowledged the text. |
| `closed_at` | Time of the outcome. |
| `outcome` | `pending`, `delivered`, `bounced` or `failed`. |
| `reason` | For `bounced` and `failed`: `no_esme`, `suspended`, `refused` or `timeout`. |
| `bounce_back_message_id` | The bounce-back, when one was sent for this text. |

A record holds no message content.
