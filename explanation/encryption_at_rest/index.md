# Encryption at Rest

Ella SMSC encrypts message content and its own secrets before writing them to disk. Encryption is always on, and needs no action.

## What is encrypted

- Message content, text and binary
- SIM data download answers
- The key that signs logins and the key that joins nodes
- The single sign-on client secret and cookie key

## The encryption key

One key protects everything, on every node of a cluster. It lives in one of two places:

- **A key file.** On a snap, Ella SMSC creates it next to the database. On Kubernetes, it comes from a Secret that the chart generates, or that you create.
- **An HSM.** The key never leaves the device. See [Use an HSM](https://docs.ellanetworks.com/smsc/how_to/use_an_hsm/index.md).

## Backups

Message content and secrets in a backup are encrypted, and the backup never holds the key. Without the key, a backup cannot be restored: keep a copy of it, apart from the backups. See [Back Up and Restore](https://docs.ellanetworks.com/smsc/how_to/back_up_and_restore/index.md).

## Locked nodes

A node that cannot use the key when it starts, because its HSM is unplugged or its key file is wrong, is locked. It stays in the cluster and keeps its copy of the data, but refuses messages and logins. It unlocks on its own once the key is back, and shows as **Locked** on the **Cluster** page until then.

A running node keeps its keys in memory: a key file or HSM that is briefly unavailable does not stop it.

## Rotating and changing the key

Ella SMSC encrypts data with data keys that it creates and stores in its database, locked by the encryption key.

- [Rotating](https://docs.ellanetworks.com/smsc/reference/api/encryption/index.md) replaces the data keys. The encryption key stays the same. Older values are re-encrypted in the background, then the old data keys are deleted.
- [Changing the key](https://docs.ellanetworks.com/smsc/how_to/change_the_encryption_key/index.md) replaces the encryption key, for example from a key file to an HSM. It is done one node at a time, without downtime, and also rotates the data keys.
