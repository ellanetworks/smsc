# Integrate with Ella Core

This guide connects Ella SMSC to Ella Core, with Ella Core as the HSS (S6c) and the MME or SMSF (SGd).

## Prerequisites

- **Ella SMSC**: installed and started, as in [Install](https://docs.ellanetworks.com/smsc/how_to/install/index.md).
- **Ella Core**: installed and started, as in its [Install](https://docs.ellanetworks.com/core/how_to/install/) guide.

The examples use these values:

| Value          | Role                               |
| -------------- | ---------------------------------- |
| `10.3.0.7`     | Ella SMSC's Diameter address       |
| `001` / `01`   | Ella Core's MCC and MNC            |
| `+15550000000` | Ella SMSC's service centre address |
| `+15550001111` | Ella Core's serving node number    |

## 1. Set the Diameter address

In `smsc.yaml`, set the address Ella Core reaches Ella SMSC on, and restart Ella SMSC:

```
diameter:
  address: 10.3.0.7
```

## 2. Set the operator

In the Ella SMSC UI, go to the **Operator** page:

- Click the edit icon next to **Operator ID (MCC/MNC)**, enter Ella Core's MCC and MNC, e.g. `001` / `01`, and click **Update**.
- Click the edit icon next to **Service Centre Address**, enter `+15550000000`, and click **Update**.
- Click the edit icon next to **Numbering**, enter your country code and prefixes, and click **Update**.

Go to the **Diameter** page and note the **Host**, e.g. `smsc-013c0a7ca824.node.epc.mnc001.mcc001.3gppnetwork.org`.

## 3. Add Ella SMSC to Ella Core

In the Ella Core UI, go to **Integrations** and open the **SMS** tab:

- Check that **Serving Node Number** is set, e.g. `+15550001111`, Ella Core's default.
- Click **Add SMSC**, enter:
  - **Name**: `smsc`
  - **Service Centre Addresses**: `+15550000000`
  - **Address**: Ella SMSC's Diameter address or host name, e.g. `10.3.0.7`
  - **Origin-Host**: the **Host** of step 2.
- For every other Ella SMSC node, click **Add Diameter Peer**, and enter its address or host name, and its **Diameter Host** from the **Cluster** page as its **Origin-Host**.
- Click **Add**.

The SMSC shows **Connected**.

## 4. Give subscribers an MSISDN

In the Ella Core UI, for each subscriber that sends or receives SMS, go to **Subscribers**, open the subscriber, click the edit icon next to **MSISDN**, enter its E.164 number, e.g. `+15551230001`, and click **Update**.

## 5. Set the SMSC number on the SIM cards

On each SIM card, set the SMSC number to `+15550000000`.

## 6. Verify

In the Ella SMSC UI, go to **Diameter**. Under **Connected Peers**, Ella Core shows **open**, with **HSS** set to **yes**.

Send an SMS between two phones. On the **Messages** page, it shows **delivered**.
