# Do Stellar wallets share stored KYC details?

Research results from 2026-12-08.

Question: does any Stellar wallet store a user's KYC details and re-send them to a third-party
SEP-12 server?

| Wallet | Answer |
| --- | --- |
| Varial (the renamed Freighter) | No |
| xBull | No |
| Lobstr | Unknown, no public evidence found |
| Beans | Unknown, no public evidence found |
| Vibrant | Unknown, no public evidence found |
| Decaf | Unknown, no public evidence found |
| Hana | Unknown, no public evidence found |

## Conclusion

No wallet was found that does this publicly, so the demo wallet page in this repository stores the
SEP-9 fields and shares them with consent to demonstrate Deliverable 2. Real wallets would need to
add this, and the checkout's fallback form covers wallets that do not.
