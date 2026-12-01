---
description: What emergency texts are in Ella SMSC, how they reach the emergency services, and which regulations they serve.
---

# Emergency Texts

Emergency texts let people text an emergency number, such as 911, 999 or 112, and reach the emergency services. Emergency services are set up on the **Emergency** page of the UI, or with the [Emergency API](../reference/api/emergency.md).

<figure markdown="span">
  ![Emergency Texts](../images/emergency_texts.svg){ width="800" }
  <figcaption>Emergency Texts</figcaption>
</figure>

## Recognising an emergency text

A text is an emergency text when the number the phone dialled is a number of an emergency service. The core and the IMS forward every text to the SMSC as an ordinary short message, so the SMSC is the first place where it can be recognised.

## Reaching the emergency service

Emergency services receive texts through text control centers (TCCs), which connect to the SMSC over SMPP, as ESMEs. The exact SMPP behaviour is in [Emergency texts](../reference/smpp.md#emergency-texts).

## Bounce-backs

A person who texts 911 and hears nothing back may wait for help that is not coming. When no TCC takes the text in time, the SMSC sends the sender a bounce-back, such as "Text to 911 is not available. Please make a voice call to 911." Bounce-backs and replies from the emergency service are delivered before the phone's other messages.

## AML

During an emergency call, a phone that supports Advanced Mobile Location (AML) sends its location in a hidden text to the emergency number. AML goes to a location aggregator rather than to the TCC, so a number can have two services: one for AML, one for texts. An AML text is never bounced back: the caller never saw it.

## Records

Every emergency text leaves a record, without its content, that is kept after the message is deleted.

## Regulations

In the United States, the FCC requires text to 911 and a bounce-back when it is not available. In the United Kingdom, Ofcom requires that people with hearing or speech impairments can text 999 and 112, and AML provides caller location.
