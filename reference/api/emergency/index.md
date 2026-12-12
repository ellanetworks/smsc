# Emergency

An emergency service relays the texts that phones send to its numbers, such as 911, to its ESMEs. Each emergency text leaves a record. See [Emergency Texts](https://docs.ellanetworks.com/smsc/explanation/emergency_texts/index.md).

## List Services

This path returns every emergency service.

| Method | Path                         |
| ------ | ---------------------------- |
| GET    | `/api/v1/emergency/services` |

### Response Fields

| Field               | Type    | Description                                                                                |
| ------------------- | ------- | ------------------------------------------------------------------------------------------ |
| `name`              | string  | Name of the service.                                                                       |
| `aml`               | boolean | Whether the service takes AML messages.                                                    |
| `numbers`           | array   | Numbers, as dialled, sorted.                                                               |
| `esmes`             | array   | ESMEs, in order of preference.                                                             |
| `esmes[].system_id` | string  | The ESME.                                                                                  |
| `esmes[].bound`     | boolean | `true` when the ESME has a receiver or transceiver session on a node of the cluster.       |
| `bounce_back`       | string  | Text of the bounce-back, sent from the number the phone texted. `null` for an AML service. |
| `suspension`        | object  | `null`, or the `at`, `by` and `reason` of the suspension.                                  |
| `created_at`        | string  | Time the service was created.                                                              |

### Sample Response

```
{
    "result": {
        "items": [
            {
                "name": "text-to-911",
                "aml": false,
                "numbers": ["911"],
                "esmes": [{"system_id": "tcc", "bound": true}],
                "bounce_back": "Text to 911 is not available. Please make a voice call to 911.",
                "suspension": null,
                "created_at": "2026-11-30T12:00:00.000Z"
            }
        ]
    }
}
```

## Create a Service

This path creates an emergency service. At most 8 services.

| Method | Path                         |
| ------ | ---------------------------- |
| POST   | `/api/v1/emergency/services` |

### Request Body

| Field         | Type    | Required     | Description                                                                                                                                                         |
| ------------- | ------- | ------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `name`        | string  | Yes          | 1 to 63 lowercase letters, digits and inner hyphens.                                                                                                                |
| `aml`         | boolean | No           | Whether the service takes [AML messages](https://docs.ellanetworks.com/smsc/explanation/emergency_texts/#aml). An AML service has no bounce-back. Default: `false`. |
| `numbers`     | array   | Yes          | 1 to 8 numbers of 1 to 20 digits.                                                                                                                                   |
| `esmes`       | array   | No           | `system_id`s of 0 to 8 ESMEs, in order of preference. Default: none.                                                                                                |
| `bounce_back` | string  | Unless `aml` | One short message: 160 GSM 7-bit septets or 70 UCS-2 characters. Absent or `null` for an AML service.                                                               |

## Get a Service

This path returns one emergency service.

| Method | Path                                |
| ------ | ----------------------------------- |
| GET    | `/api/v1/emergency/services/{name}` |

The response is a service, as in [List Services](#list-services).

## Update a Service

This path replaces the fields of a service. A suspension stays.

| Method | Path                                |
| ------ | ----------------------------------- |
| PUT    | `/api/v1/emergency/services/{name}` |

The request body is as in [Create a Service](#create-a-service).

## Delete a Service

This path deletes a service. The records of its texts stay.

| Method | Path                                |
| ------ | ----------------------------------- |
| DELETE | `/api/v1/emergency/services/{name}` |

## Suspend a Service

This path suspends a service: every text to it is bounced back with reason `suspended`.

| Method | Path                                        |
| ------ | ------------------------------------------- |
| POST   | `/api/v1/emergency/services/{name}/suspend` |

### Request Body

| Field    | Type   | Required | Description          |
| -------- | ------ | -------- | -------------------- |
| `reason` | string | Yes      | 1 to 200 characters. |

## Resume a Service

This path resumes a suspended service.

| Method | Path                                       |
| ------ | ------------------------------------------ |
| POST   | `/api/v1/emergency/services/{name}/resume` |

## List Records

This path returns the records of emergency texts, newest first. Each request is an audit event, `read_emergency_texts`.

| Method | Path                      |
| ------ | ------------------------- |
| GET    | `/api/v1/emergency/texts` |

### Query Parameters

| Parameter      | Description                                                                  |
| -------------- | ---------------------------------------------------------------------------- |
| `service`      | Name of a service.                                                           |
| `outcome`      | `pending`, `delivered`, `bounced` or `failed`.                               |
| `from`         | E.164 number of the phone, such as `+15551230001`.                           |
| `start`, `end` | RFC 3339 times: received at or after `start`, before `end`.                  |
| `before`       | Records with an `id` below this one: the `next_before` of the previous page. |
| `limit`        | 1 to 500. Default: `50`.                                                     |

### Response Fields

`items` holds the records, and `next_before` the `before` of the next page, absent on the last page.

| Field                    | Type    | Description                                                                 |
| ------------------------ | ------- | --------------------------------------------------------------------------- |
| `id`                     | int     | The record.                                                                 |
| `message_id`             | int     | The emergency text, until its message retention passes.                     |
| `service`                | string  | The service's name, as at receipt.                                          |
| `aml`                    | boolean | Whether the text was an AML message.                                        |
| `imsi`                   | string  | The phone's IMSI, when the MME, SMSF or IP-SM-GW sent it.                   |
| `from`                   | string  | The phone's number.                                                         |
| `number`                 | string  | The number dialled.                                                         |
| `received_at`            | string  | Time of receipt.                                                            |
| `esme`                   | string  | `system_id` of the last ESME the text went to.                              |
| `failovers`              | int     | Times the text went to a next ESME.                                         |
| `acknowledged_at`        | string  | Time an ESME acknowledged the text.                                         |
| `closed_at`              | string  | Time of the outcome.                                                        |
| `outcome`                | string  | `pending`, `delivered`, `bounced` or `failed`.                              |
| `reason`                 | string  | For `bounced` and `failed`: `no_esme`, `suspended`, `refused` or `timeout`. |
| `bounce_back_message_id` | int     | The bounce-back, when one was sent for this text.                           |

### Sample Response

```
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

This path returns one record. Each request is an audit event, `read_emergency_texts`.

| Method | Path                           |
| ------ | ------------------------------ |
| GET    | `/api/v1/emergency/texts/{id}` |

The response is a record, as in [List Records](#list-records).

## Count Records

This path returns the number of emergency texts by service and outcome. It is not an audit event.

| Method | Path                             |
| ------ | -------------------------------- |
| GET    | `/api/v1/emergency/texts/counts` |

### Query Parameters

| Parameter | Description                                  |
| --------- | -------------------------------------------- |
| `start`   | RFC 3339 time: received at or after `start`. |

### Response Fields

| Field             | Type   | Description                                                                        |
| ----------------- | ------ | ---------------------------------------------------------------------------------- |
| `items`           | array  | One item for each service and outcome with texts, sorted by service, then outcome. |
| `items[].service` | string | The service's name, as at receipt.                                                 |
| `items[].outcome` | string | `pending`, `delivered`, `bounced` or `failed`.                                     |
| `items[].count`   | int    | Number of texts.                                                                   |

### Sample Response

```
{
    "result": {
        "items": [
            { "service": "text-to-911", "outcome": "pending", "count": 1 },
            { "service": "text-to-911", "outcome": "delivered", "count": 12 }
        ]
    }
}
```
