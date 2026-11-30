---
description: RESTful API reference for the emergency services and emergency text records of Ella SMSC.
---

# Emergency

An emergency service relays the texts that phones send to its numbers to its ESMEs, and bounces them back when it cannot. See [Emergency Texts](../emergency_texts.md).

| Permission | Roles | Paths |
| ---------- | ----- | ----- |
| Read services | Admin, Read Only, Network Manager | `GET /api/v1/emergency/services`, `GET /api/v1/emergency/services/{name}` |
| Manage services | Admin, Network Manager | `POST`, `PUT` and `DELETE` on `/api/v1/emergency/services` |
| Suspend and resume | Admin, Network Manager | `POST /api/v1/emergency/services/{name}/suspend`, `/resume` |
| Read records | Admin, Network Manager | `GET /api/v1/emergency/texts`, `/texts/{id}`, `/texts/export` |

Managing, suspending and resuming services needs an access token: an API token gets `403`.

## List Services

| Method | Path                          |
| ------ | ----------------------------- |
| GET    | `/api/v1/emergency/services`  |

### Response Fields

| Field | Type | Description |
| ----- | ---- | ----------- |
| `name` | string | Name of the service. |
| `aml` | boolean | Whether the service takes AML messages. |
| `numbers` | array | Numbers, as dialled, sorted. |
| `esmes` | array | ESMEs, in order of preference. |
| `esmes[].system_id` | string | The ESME. |
| `esmes[].bound` | boolean | `true` when the ESME has a receiver or transceiver session on a node of the cluster. |
| `deadline_seconds` | int | Seconds from receipt to an acknowledgement before a text is bounced back. |
| `bounce_back.enabled` | boolean | Whether a text that cannot be delivered is bounced back. |
| `bounce_back.text` | string | Text of the bounce-back. |
| `bounce_back.sender` | string | Sender of the bounce-back. |
| `suspension` | object | `null`, or the `at`, `by` and `reason` of the suspension. |
| `available` | boolean | `true` when the service is not suspended and one of its ESMEs is bound. |
| `created_at` | string | Time the service was created. |

### Sample Response

```json
{
    "result": {
        "items": [
            {
                "name": "text-to-911",
                "aml": false,
                "numbers": ["911"],
                "esmes": [{"system_id": "tcc", "bound": true}],
                "deadline_seconds": 30,
                "bounce_back": {
                    "enabled": true,
                    "text": "Text to 911 is not available. Please make a voice call to 911.",
                    "sender": "911"
                },
                "suspension": null,
                "available": true,
                "created_at": "2026-11-30T12:00:00.000Z"
            }
        ]
    }
}
```

## Create a Service

| Method | Path                          |
| ------ | ----------------------------- |
| POST   | `/api/v1/emergency/services`  |

### Request Body

| Field | Type | Required | Description |
| ----- | ---- | -------- | ----------- |
| `name` | string | Yes | 1 to 63 lowercase letters, digits and inner hyphens. |
| `aml` | boolean | No | Whether the service takes [AML messages](../emergency_texts.md#aml-messages). An AML service has no bounce-back. Default: `false`. |
| `numbers` | array | Yes | 1 to 8 numbers of 1 to 20 digits. |
| `esmes` | array | No | `system_id`s of 0 to 8 ESMEs, in order of preference. Default: none. |
| `deadline_seconds` | int | No | 5 to 300. Default: `30`. |
| `bounce_back` | object | No | `enabled`, `text` and `sender`. When enabled or set, `text` fits one short message, 160 GSM 7-bit or 70 UCS-2 characters, and `sender` is 1 to 20 digits, or a name of 1 to 11 letters and digits. Default: disabled. |

### Response Codes

| Code  | Description |
| ----- | ----------- |
| `201` | The service. |
| `400` | Invalid field, or an ESME that does not exist. |
| `409` | A service has the name, or another service of the same `aml` has one of the numbers, or one of the numbers is in an ESME route. |

## Get a Service

| Method | Path                                 |
| ------ | ------------------------------------ |
| GET    | `/api/v1/emergency/services/{name}`  |

The response is a service, as in [List Services](#list-services).

## Update a Service

This path replaces the service's fields. A suspension stays. Without `name`, the name stays.

| Method | Path                                 |
| ------ | ------------------------------------ |
| PUT    | `/api/v1/emergency/services/{name}`  |

The request body is as in [Create a Service](#create-a-service). The response codes are those of [Create a Service](#create-a-service), with `200` for the service and `404` for no service with the name.

## Delete a Service

The records of the service's texts stay.

| Method | Path                                 |
| ------ | ------------------------------------ |
| DELETE | `/api/v1/emergency/services/{name}`  |

### Response Codes

| Code  | Description |
| ----- | ----------- |
| `200` | Deleted. |
| `404` | No service with the name. |
| `409` | A text to the service is being delivered. |

## Suspend a Service

While suspended, every text to the service is bounced back with reason `suspended`.

| Method | Path                                         |
| ------ | -------------------------------------------- |
| POST   | `/api/v1/emergency/services/{name}/suspend`  |

### Request Body

| Field | Type | Required | Description |
| ----- | ---- | -------- | ----------- |
| `reason` | string | Yes | 1 to 200 characters. |

## Resume a Service

| Method | Path                                        |
| ------ | ------------------------------------------- |
| POST   | `/api/v1/emergency/services/{name}/resume`  |

## List Records

Newest first. Each request is an audit event, `read_emergency_texts`.

| Method | Path                       |
| ------ | -------------------------- |
| GET    | `/api/v1/emergency/texts`  |

### Query Parameters

| Parameter | Description |
| --------- | ----------- |
| `service` | Name of a service. |
| `outcome` | `pending`, `delivered`, `bounced` or `failed`. |
| `from` | E.164 number of the phone, such as `+15551230001`. |
| `start`, `end` | RFC 3339 times: received at or after `start`, before `end`. |
| `before` | Records with an `id` below this one: the `next_before` of the previous page. |
| `limit` | 1 to 500. Default: `50`. |

### Response Fields

`items` holds the records, with the fields of [Records](../emergency_texts.md#records). `next_before` is absent on the last page.

### Sample Response

```json
{
    "result": {
        "items": [
            {
                "id": 12,
                "message_id": 4810,
                "service": "text-to-911",
                "aml": false,
                "imsi": "001010000000001",
                "from": "+15551230001",
                "number": "911",
                "received_at": "2026-11-30T12:00:00.000Z",
                "esme": "tcc",
                "failovers": 0,
                "acknowledged_at": "2026-11-30T12:00:00.412Z",
                "closed_at": "2026-11-30T12:00:00.412Z",
                "outcome": "delivered"
            }
        ],
        "next_before": 12
    }
}
```

## Get a Record

An audit event, `read_emergency_texts`.

| Method | Path                            |
| ------ | ------------------------------- |
| GET    | `/api/v1/emergency/texts/{id}`  |

## Export Records

Every record that matches, newest first, as CSV with a header row and the columns `id`, `message_id`, `service`, `aml`, `imsi`, `from`, `number`, `received_at`, `esme`, `failovers`, `acknowledged_at`, `closed_at`, `outcome`, `reason` and `bounce_back_message_id`. An audit event, `export_emergency_texts`.

| Method | Path                              |
| ------ | --------------------------------- |
| GET    | `/api/v1/emergency/texts/export`  |

The query parameters are `service`, `outcome`, `from`, `start` and `end`, as in [List Records](#list-records).
