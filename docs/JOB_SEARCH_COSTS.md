# Job search costs

## Measured run

Search for **software engineer** in **Nigeria**, with a one-month cutoff. Temporal start time was **23 Dec 2026, 16:31 WAT**. The search returned six jobs and started research for four employers. Three companies were resolved.

| Work | Recorded model cost | Serper queries | Estimated USD | Estimated NGN |
| --- | ---: | ---: | ---: | ---: |
| Job discovery | $0.001577188 | 26 | $0.027577188 | ₦41.37 |
| Canonical | $0.002752892 | 5 | $0.007752892 | ₦11.63 |
| Friends from the City (unresolved) | $0.000609744 | 1 | $0.001609744 | ₦2.41 |
| Ogbon | $0.000614924 | 1 | $0.001614924 | ₦2.42 |
| Payabli | $0.000610336 | 1 | $0.001610336 | ₦2.42 |
| **Company research subtotal** | **$0.004587896** | **8** | **$0.012587896** | **₦18.88** |
| **End-to-end total** | **$0.006165084** | **34** | **$0.040165084** | **₦60.25** |

Average per company research attempt was **$0.003146974 (₦4.72)**, including the attempt that found no verified domain. Rounded naira line items can differ from subtotals by a kobo.

[Temporal execution](http://localhost:8081/namespaces/default/workflows/job-discovery-1-a9b40f0d-2555-4d43-ba34-e2a95ea50c49/01a2a387-ccc6-77ee-962b-50c84e67efda/history)

## Estimate for 50 unique unresolved employers

| Work | Calculation | Estimated USD | Estimated NGN |
| --- | --- | ---: | ---: |
| Job discovery | Discovery cost from the measured run | $0.027577188 | ₦41.37 |
| Company research | 50 × $0.003146974 | $0.157348700 | ₦236.02 |
| **Total** | | **$0.184925888** | **₦277.39** |

The estimate holds search effort constant and assumes every result requires its own company research run. The four observed attempts are a small sample. The number of searches and model calls can vary with the evidence available.

Model costs come from Temporal activity responses and were cross-checked against the Postgres cost ledger. The Serper estimate uses the public Starter price of **$0.001 per query**. Page fetches used the worker's local scraper. Infrastructure and taxes are excluded. Naira values use **₦1,500 per $1**. [Serper pricing](https://serper.dev/#pricing)
