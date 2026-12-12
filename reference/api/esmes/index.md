# ESMEs

An ESME account is what an application, such as an OTA platform, uses to bind to the [SMPP listener](https://docs.ellanetworks.com/smsc/reference/smpp/index.md), acting as its user. Managing ESMEs requires Admin and an access token.

## List ESMEs

This path returns every ESME, with its sessions.

| Method | Path            |
| ------ | --------------- |
| GET    | `/api/v1/esmes` |

### Response Fields

| Field                       | Type   | Description                                                                                                                                                      |
| --------------------------- | ------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `system_id`                 | string | The `system_id` the ESME binds with.                                                                                                                             |
| `user`                      | string | Email of the user the ESME acts as.                                                                                                                              |
| `allowed_networks`          | array  | IP prefixes the ESME may bind from.                                                                                                                              |
| `routes`                    | array  | Destination numbers the ESME receives, sorted by their first number: a number, such as `4000`, or a range, such as `40000-40099` or `+15551230000-+15551230999`. |
| `created_at`                | string | Time the ESME was created.                                                                                                                                       |
| `sessions`                  | array  | Bound sessions, oldest first.                                                                                                                                    |
| `sessions[].bind_type`      | string | `transmitter`, `receiver` or `transceiver`.                                                                                                                      |
| `sessions[].remote_address` | string | Address and port of the client.                                                                                                                                  |
| `sessions[].bound_at`       | string | Time of the bind.                                                                                                                                                |
| `emergency_services`        | array  | Names of the [emergency services](https://docs.ellanetworks.com/smsc/reference/api/emergency/index.md) that list the ESME.                                       |

The password is never returned.

### Sample Response

```
{
    "result": {
        "items": [
            {
                "system_id": "ota",
                "user": "ota@example.com",
                "allowed_networks": ["10.1.0.0/24"],
                "routes": ["4000"],
                "created_at": "2026-10-27T18:40:02.118Z",
                "sessions": [
                    {
                        "bind_type": "transceiver",
                        "remote_address": "10.1.0.5:40312",
                        "bound_at": "2026-10-27T18:41:55.906Z"
                    }
                ],
                "emergency_services": []
            }
        ]
    }
}
```

## Create an ESME

At most 50 ESMEs. Without a `password`, the SMSC generates one of 8 letters and digits, and returns it as `password` in this response only.

| Method | Path            |
| ------ | --------------- |
| POST   | `/api/v1/esmes` |

### Request Body

| Field              | Type   | Required | Description                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           |
| ------------------ | ------ | -------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `system_id`        | string | Yes      | 1 to 15 printable ASCII characters (SMPP 3.4 §4.1.1).                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 |
| `user`             | string | Yes      | Email of an existing user, the user the ESME acts as.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 |
| `password`         | string | No       | 1 to 8 printable ASCII characters (SMPP 3.4 §4.1.1). Default: generated.                                                                                                                                                                                                                                                                                                                                                                                                                                                              |
| `allowed_networks` | array  | No       | IP prefixes, such as `10.1.0.0/24` or `2001:db8::/64`, at most 50. Default: none, which allows no address.                                                                                                                                                                                                                                                                                                                                                                                                                            |
| `routes`           | array  | No       | Destination numbers the ESME receives, at most 64. A route is a number, or a range of two numbers of the same length joined by `-`, first the lower: 1 to 20 digits for a dialled number, such as the short code `4000` or `40000-40099`, or `+` and 1 to 15 digits for an international number, such as `+15551230000-+15551230999`. Routes of the same form must not overlap, on this ESME or another. See [Routed messages](https://docs.ellanetworks.com/smsc/reference/smpp/#routed-messages) for how they match. Default: none. |

### Sample Request

```
{
    "system_id": "ota",
    "user": "ota@example.com",
    "allowed_networks": ["10.1.0.0/24"],
    "routes": ["4000"]
}
```

### Sample Response

```
{
    "result": {
        "system_id": "ota",
        "user": "ota@example.com",
        "allowed_networks": ["10.1.0.0/24"],
        "routes": ["4000"],
        "created_at": "2026-10-27T18:40:02.118Z",
        "sessions": [],
        "emergency_services": [],
        "password": "q7Rk2LxW"
    }
}
```

## Get an ESME

This path returns one ESME, with its sessions.

| Method | Path                        |
| ------ | --------------------------- |
| GET    | `/api/v1/esmes/{system_id}` |

### Path Parameters

| Name        | Type   | Description                               |
| ----------- | ------ | ----------------------------------------- |
| `system_id` | string | The `system_id` of the ESME, URL-encoded. |

## Update an ESME

This path replaces the allowed networks of an ESME, and its routes and its password when they are given. A new password or a change of the allowed networks closes its sessions, which bind again under the new settings. A change of the routes alone keeps them. The `system_id` and the user cannot be changed.

| Method | Path                        |
| ------ | --------------------------- |
| PUT    | `/api/v1/esmes/{system_id}` |

### Request Body

| Field              | Type   | Required | Description                                                                                                                    |
| ------------------ | ------ | -------- | ------------------------------------------------------------------------------------------------------------------------------ |
| `password`         | string | No       | 1 to 8 printable ASCII characters. Without it, the password stays.                                                             |
| `allowed_networks` | array  | Yes      | As in [Create an ESME](#create-an-esme).                                                                                       |
| `routes`           | array  | No       | As in [Create an ESME](#create-an-esme). The routes are replaced as a set: `[]` removes them all. Without it, the routes stay. |

## Delete an ESME

This path deletes an ESME, closes its sessions, drops the receipts and SIM answers not yet sent to it, and fails the messages waiting on a receiver of it, with a status report to their senders when they asked for one. Its messages stay, as its user's. Deleting the user deletes its ESMEs.

| Method | Path                        |
| ------ | --------------------------- |
| DELETE | `/api/v1/esmes/{system_id}` |

### Sample Response

```
{
    "result": {
        "message": "ESME deleted successfully"
    }
}
```
