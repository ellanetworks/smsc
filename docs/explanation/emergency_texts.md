---
description: Why and how Ella SMSC handles emergency texts, which rules it serves, and what it leaves to other parts of the network.
---

# Emergency Texts

Some regulators require operators to carry texts to emergency numbers. In the United States, 47 CFR 9.10(q) requires text to 911, with an automatic bounce-back when a text cannot be delivered. In the United Kingdom, Ofcom General Condition C5.10 requires users with hearing or speech impairments to be able to text 999 and 112. Ella SMSC handles these texts with emergency services. See [Emergency Texts](../reference/emergency_texts.md) for the details.

## Why the SMSC

A phone sends a text over NAS, through an MME or SMSF, or over IP, through an IP-SM-GW. All three forward it to the SMSC of the service centre address with MO-Forward-Short-Message (TS 29.338 §6.2.1.2), without treating a text to 911 as an emergency: 3GPP defines no emergency SMS procedure. The SMSC is the first place where every text, from any core and any IMS, can be recognised as an emergency text. Handling them there works the same whether the network is Ella Core, a third-party core, or Ella IMS.

## Recognised as dialled

The SMSC matches the recipient as the phone dialled it, before converting it to an international number. Converted, `911` would become `1911` in the United States, a number that could belong to anyone. `+911…` is an Indian number, so a recipient the phone sent in international format never matches.

Only phones send emergency texts. The API and ESMEs cannot send to an emergency number: an application could otherwise send texts to a PSAP that no person wrote, and a TCC's own reply to `911` would come back to it.

## ESMEs over SMPP

Text control centers (TCCs) and the UK emergency SMS service connect to an SMSC over SMPP. FCC 14-118 describes the TCC as the part of the SMSC that routes texts to the right PSAP, which small operators reach through a third-party TCC. An emergency service therefore has an ordered list of ESMEs. When one refuses a text, does not answer, or is not bound, the text goes to the next. A TCC should bind to more than one node of a cluster, so that losing a node does not lose the TCC.

## Bounce-backs

47 CFR 9.10(q) requires a bounce-back when text to 911 is not available, and FCC 14-118 when a text cannot be routed to a PSAP. The SMSC sends one when the service has no bound ESME, is suspended, every ESME refused the text, or none acknowledged it before the deadline. It sends none after an ESME acknowledged the text: what happens after the TCC is the TCC's and the PSAP's, and the rule does not require a bounce-back for a failure in the PSAP network that the operator was not told of.

The deadline is a trade-off. Too long, and a user in an emergency waits to learn that their text went nowhere. Too short, and a text the TCC would have taken is bounced, telling the user that text to 911 is unavailable when it was not. The default is 30 seconds. `ellasmsc_emergency_text_ack_duration_seconds` shows how close acknowledgements come to it.

The phone gets its RP-ACK as soon as the SMSC stores the text, as for any text. The bounce-back is a separate message, so a concatenated text gets one bounce-back, not one per part.

## Priority

Bounce-backs and replies from the emergency service are delivered before the phone's other messages, with SM-RP-PRI, which asks the HSS to return the serving node even when it has marked the phone as unreachable (TS 23.040 §3.2.5). Ofcom defines SMS access as the ability to send and receive, so replies matter as much as texts. Messages from ESMEs that no service lists keep no priority, whatever their `priority_flag`, so that applications cannot jump the queue.

## AML

When a phone that supports Advanced Mobile Location (AML) calls an emergency number, it also sends a short message to that number, such as 999, with the location the handset found by GNSS, Wi-Fi or the cell (ETSI TS 103 625). Ofcom General Condition A3.6(d) requires handset-derived caller location where available, and AML carries it. The phone hides the message, so a bounce-back would show the user a reply to something they never sent, in the middle of a call. AML messages are never bounced back.

AML goes to an aggregator, not to the service that answers people's texts, so the same number can belong to two services: one for AML, one for texts. The SMSC tells them apart by the `A"ML=` header that TS 103 625 puts at the start of every AML message.

## Location

US rules require routing a text to the PSAP that a voice call from the same place would reach, and sending location with it. The SMSC does not have that location. The serving cell may come in MO-Forward-Short-Message (TS 29.338 Release 18 and 19), but it is optional, and no Ella product sends it yet. FCC 14-118 describes the deployment that works without it: the TCC asks a location server in the operator's network for the location of the sender, by MSISDN. The SMSC passes the MSISDN, and does not wait for location. A location server belongs with the core, which knows where phones are; built into the SMSC, it would duplicate the core and still only know the cells it was told of.

## Charging

Ella SMSC charges nothing. Texts to emergency numbers are free as far as the SMSC goes, but the charging of the core or the IMS sees an ordinary short message, so the operator must zero-rate the emergency numbers there.

## Records

Every emergency text leaves a record: who sent it, to which number, when, to which ESME, and with what outcome. It holds no content, and outlives the message. 47 CFR 9.10(k) requires keeping data on 911 calls for two years. As read, it covers calls, not texts, but PSAPs and regulators ask for text records as they do for calls, so records are kept for 730 days by default. An operator can shorten this. Reading records is a separate permission, and every read is an audit event.
