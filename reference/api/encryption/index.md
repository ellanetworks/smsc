# Encryption

The path requires Admin and an access token: an API token gets `403`.

## Rotate the Keys

This path rotates the encryption keys.

| Method | Path                        |
| ------ | --------------------------- |
| POST   | `/api/v1/encryption/rotate` |

### Sample Response

```
{
    "result": {
        "message": "Encryption keys rotated"
    }
}
```
