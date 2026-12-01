---
description: Send the texts that phones send to an emergency number to an emergency service over SMPP.
---

# Route Emergency Texts

## 1. Create an ESME for the emergency service

Go to **SMPP**, click **Add ESME**, and set **System ID**, such as `tcc`, **User**, **Password** and **Allowed networks**. Leave **Routes** empty.

## 2. Create the emergency service

Go to **Emergency** and click **Add Service**. Set **Name**, such as `text-to-911`, **Numbers**, such as `911`, and add `tcc` in **ESMEs**. Set **Bounce-back text**, such as `Text to 911 is not available. Please make a voice call to 911.` Click **Add**.

## 3. Route AML messages

Where phones send AML messages, such as to 999 and 112 in the United Kingdom, click **Add Service** again. Set the same **Numbers**, check **AML**, and add the AML aggregator's ESME in **ESMEs**. Click **Add**.

## 4. Bind the emergency service

Ask the emergency service to bind `tcc` as a receiver or transceiver. In a cluster, ask it to bind to at least two nodes.

On the **Emergency** page, `tcc` shows as bound.
