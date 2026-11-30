---
description: Send the texts that phones send to an emergency number to an emergency service over SMPP, and bounce them back when it cannot take them.
---

# Route Emergency Texts

This guide sends the texts that phones send to an emergency number, such as `911`, to an emergency service, such as a text control center, over SMPP 3.4. When the service cannot take a text, the phone gets a bounce-back.

## Prerequisites

- **Ella SMSC**: installed, as in [Install](install.md), with the SMPP listener enabled, as in steps 1 and 2 of [Send (U)SIM Data Download Messages over SMPP](send_sim_data_download_messages_over_smpp.md).
- **A user** with the Admin role, logged in to the UI.
- **The emergency service's SMPP details**: the IP prefix it connects from, and a `system_id` and password agreed with its operator.
- **No ESME route** that holds the emergency number.

## 1. Create an ESME for the emergency service

Go to **Users**, and create a user for the emergency service, such as `tcc@example.com`, with the Submitter role.

Go to **SMPP**, click **Add ESME**, and set **System ID** to `tcc`, **User** to the new user, **Password** to the agreed password, and **Allowed networks** to its IP prefix. Leave **Routes** empty.

## 2. Create the emergency service

Go to **Emergency**, click **Add Service**, and set **Name**, such as `text-to-911`, and **Numbers**, such as `911`.

## 3. Add the ESME

Click **Edit** on the service. In **ESMEs**, add `tcc`. To fail over to a second ESME, add it after the first. Click **Update**.

## 4. Set the bounce-back

In the same dialog, check **Bounce back texts that cannot be delivered**, and set **Bounce-back text**, such as `Text to 911 is not available. Please make a voice call to 911.`, and **Bounce-back sender**, such as `911`. The text must fit one short message: the dialog shows its encoding and length. Click **Update**.

## 5. Route AML messages

Where phones send AML location messages to the emergency numbers, such as 999 and 112 in the United Kingdom, click **Add Service**, set **Name**, such as `aml`, the same **Numbers**, check **AML**, and add the AML aggregator's ESME in **ESMEs**. Click **Add**.

## 6. Bind the emergency service

Ask the emergency service to bind as a transceiver, to `<host-ip>` port `2775` over TLS, with the `system_id` `tcc` and the agreed password. In a cluster, ask it to bind to at least two nodes.

On the **Emergency** page, `tcc` shows **Bound as a receiver**, and the service shows **Available**.

## 7. Test

With the emergency service's operator, send a text to the emergency number from a phone on the network. Under **Records**, the text shows outcome **Delivered**.

## Next steps

- In the charging of the core and the IMS, zero-rate short messages to the emergency numbers.
- See [Emergency Texts](../reference/emergency_texts.md) for failover, deadlines and bounce-backs.
