---
description: RESTful API reference for the encryption keys of Ella SMSC.
---

# Encryption

The path requires Admin and an access token: an API token gets `403`.

## Rotate the Keys

This path rotates the encryption keys.

| Method | Path                         |
| ------ | ---------------------------- |
| POST   | `/api/v1/encryption/rotate`  |

### Sample Response

```json
{
    "result": {
        "message": "Encryption keys rotated"
    }
}
```

