---
description: Reference of the 3GPP specifications Ella SMSC implements.
---

# 3GPP Compliance

Ella SMSC implements the 3GPP SMSC of TS 23.040, with the S6c, SGd and Gdd Diameter interfaces of TS 29.338.

!!! note

    Open an [issue](https://github.com/ellanetworks/smsc/issues) if you notice a 3GPP-compliance gap or require a new capability for a production deployment.

## Supported

### SGd and Gdd (TS 29.338)

- **MO-Forward-Short-Message**, received: a phone's short message, from its MME, SGSN, SMSF or IP-SM-GW.
- **MT-Forward-Short-Message**, sent: a short message or a status report, to the phone's MME, SGSN, IP-SM-GW, or SMSF for 3GPP or non-3GPP access.

### S6c (TS 29.338)

- **Send-Routing-Info-for-SM**, sent: the serving nodes of the recipient, for a short message or a status report. SM-RP-PRI is set for the bounce-back of an [emergency text](../explanation/emergency_texts.md) and for a message from an ESME of an emergency service (§5.3.3.4).
- **Report-SM-Delivery-Status**, sent: the outcome of a delivery, which sets or clears the HSS's message waiting data.
- **Alert-Service-Centre**, received: the recipient, or the Alert MSISDN of its subscription, can be reached again.

### Diameter routing (RFC 6733, GSMA IR.88)

- **Static peers.** Over SCTP, multi-homed.
- **Realm routing.** Per realm and application, with a default route, and Destination-Host kept.
- **Failover.** By priority, with load sharing, and the T flag on retransmission.

### Short messages (TS 23.040)

- **TPDUs.** SMS-SUBMIT received; SMS-DELIVER and SMS-STATUS-REPORT sent; SMS-SUBMIT-REPORT with the TP-Failure-Cause of a refused SMS-SUBMIT.
- **Store and forward.** Messages to a phone are delivered in order, one at a time, and announce the next with TP-More-Messages-to-Send.
- **Validity period.** Relative, absolute and enhanced formats, including single-shot messages.
- **Status reports.** On the delivery, failure, expiry or replacement of a message whose sender set TP-Status-Report-Request.
- **Relaying to an SME.** A message whose recipient number matches a route of an ESME is relayed to that ESME over SMPP.
- **Reject duplicates.** TP-Reject-Duplicates.
- **Replace short message.** Replace types 1 to 7 of TP-Protocol-Identifier, from phones, the API and SMPP. A message replaces only one from the same submitter: a phone's, one from the same phone (TS 23.040 §2.1.1); the API's or an ESME's, one of the same user or ESME.
- **Binary messages from the API and SMPP.** TP-Protocol-Identifier, TP-Data-Coding-Scheme, TP-User-Data-Header and TP-User-Data delivered unchanged, including (U)SIM data download.
- **SMS-DELIVER-REPORT.** Kept from each delivery: in the SM-RP-UI of a successful MT-Forward-Short-Message answer, and in the SM-Diagnostic-Info of an SM Delivery Failure.
- **(U)SIM data download error.** A message whose SMS-DELIVER-REPORT has the TP-Failure-Cause `usim_data_download_error` fails without another attempt.
- **SC time stamps.** Distinct for the messages to a phone.
- **Numbering.** International, national and unknown types of number, converted to international with the operator's numbering plan.

### Emergency texts (TS 22.101)

- **Short messages to an emergency number (§10.11).** Relayed to the [emergency service](../explanation/emergency_texts.md) of that number over SMPP, and its replies routed back to the sender.

## Not supported

- **SMS-COMMAND.** Refused with the TP-Failure-Cause `command_unsupported`.
- **Telematic interworking.** Refused with the TP-Failure-Cause `telematic_interworking_not_supported`.
- **Device triggering from phones.** Refused with the TP-Failure-Cause `unspecified_tp_pid_error`.
- **SMSMI-Correlation-ID.** A short message that carries one is refused with DIAMETER_ERROR_FACILITY_NOT_SUPPORTED.
- **Diameter over TCP.**
- **Delivery to an MSC-Number.**
- **Destination-Host in Report-SM-Delivery-Status.**
- **MAP over SS7.**
- **Routing to other networks' HSSs.** Send-Routing-Info-for-SM goes to the operator's realm only, not the realm of the recipient's MSISDN (TS 29.338 §5.3.1.1.2).
