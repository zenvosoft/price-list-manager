# Price List Manager

Keeps the prices of a consumer brand by channel and date. An editor prepares a list, the application checks it, a second person approves it, and from the first day on everybody finds the same price. For makers of food, drinks, cosmetics and household goods that sell through trade, key accounts, a web shop or several countries.

**Status:** compiled with Go 1.27.5 and checked on Windows on 22 December 2026 by unit tests of the price rules and by an automated run
through its pages, forms, file import and API with test data. It has not been used in production: try it with your own prices first.

## Features

- **Channels** with currency, decimals, tax setting, margin floor and days of notice. A key account can take the prices it does not have itself from another channel.
- **Standard lists** that apply until the next one, and **temporary lists** for promotions with a last day.
- **Quantity prices**: a lower price from a number of units on.
- **Calculated drafts**: copy a list, change it by percent or to a target margin, for one category, with rounding such as 0.05 or .99 endings.
- **Checks before approval**: below cost, below the margin floor, steep change, higher price without notice, forgotten product, wrong quantity prices, two promotions at once.
- **Second person**: nobody approves a list they worked on. The approver sees the warnings and the explanation.
- **Find a price** by channel, product, date and quantity, with the way the price was found. Works for past and future dates.
- **Prices by date**: the complete list of a channel on any day, with the next price, as page, print or CSV.
- **Published lists**: a secret address that customers open without a sign-in. It shows no costs and no past prices.
- **Compare channels**: net prices in one currency, margins, differences and missing prices.
- **Price history** of every product in every channel.
- **CSV import** of products and prices: all lines or none, with every wrong line named.
- **JSON API** for an ERP, web shop or order form.

## How it works

1. An approver sets the company currency and adds the channels.
2. An editor adds or imports products with cost and tax class.
3. The editor makes a draft: empty, or as a copy of another list. The page shows the old price, change and margin of each line.
4. The editor corrects what the checks call an error, explains the warnings and submits the list.
5. An approver approves it or sends it back with a reason.
6. The list comes into force on its first day by itself. Before that day it can be withdrawn. Afterwards only a new list replaces it, so old prices stay on record.

<!-- included -->
## Included in the application

- Setup page that creates the first administrator with a one-time code from the console
- Users with four roles, password change and an administrator page to manage them
- API tokens with their own role, which can be revoked at any time
- Audit trail of changes, with who, when and what
- Download of a backup of all records from the browser
- Pages that adapt to phones, tablets and wide screens, and a print layout
- One program file with all pages inside: no database server, no Node.js, no Docker, no third-party packages
<!-- /included -->

## Run

Needs Go 1.24 or later and nothing else.

    go run .

Open http://127.0.0.1:8142 and enter the setup code printed in the terminal.

| Variable | Default | Meaning |
|---|---|---|
| `ADDR` | `127.0.0.1:8142` | listen address |
| `DATA_DIR` | `data` | data folder; one running copy per folder |
| `TLS_CERT`, `TLS_KEY` | – | serve HTTPS |
| `COOKIE_SECURE` | – | set to `true` behind an HTTPS proxy |

Published lists are opened by people outside your company. Use HTTPS and your normal web server or proxy in front for that.

## Import files

The first line names the columns. The separator is a comma, a semicolon or a tab. Amounts use a decimal point.

    code,name,category,barcode,pack,tax_class,cost
    BIS-01,Oat biscuits 200 g,Biscuits,4006381333931,12,standard,1.00

    sku,price,from_qty
    BIS-01,2.00,1
    BIS-01,1.80,100

## Rules and formulas

- Search order for a price: temporary lists of the channel, its standard list, then the same in the channel above it. The first list that has the product for the quantity gives the price, **even if another one is lower**. The checks warn when a promotion hides a lower quantity price.
- A standard list is complete. A product that is not in the new list has no price from its first day on, unless a channel above has one.
- If two standard lists of a channel start on the same day, the one approved last applies. This is the way to correct a mistake on the first day.
- If two temporary lists have the same product, the one that started later goes first.
- Net price = price ÷ (1 + tax ÷ 100) if prices include tax, × rate of the channel. Quantities are units, not cases.
- Margin = (net price − cost) ÷ net price × 100.
- Price for a target margin = cost ÷ (1 − margin ÷ 100) ÷ rate, plus tax if prices include it. Quantity prices keep their ratio to the first price.
- Difference between channels = (highest net price − lowest net price) ÷ lowest net price × 100, for one unit.
- Rounding goes to the nearest allowed value; exactly half goes up.
- Prices are whole ten-thousandths of a currency unit inside, so no amount is changed by binary fractions.
- A date is a calendar date in the time zone of the server. A list starts at midnight there.

<!-- pages -->
## Pages

| Page | Address | Lowest role |
|---|---|---|
| Overview | `/dashboard` | Order desk |
| Find a price | `/lookup` | Order desk |
| Prices by date | `/prices` | Order desk |
| Price lists | `/lists` | Order desk |
| Compare channels | `/compare` | Price editor |
| Products | `/products` | Order desk |
| Channels | `/channels` | Order desk |
| Settings | `/settings` | Price approver |
| Users | `/admin/users` | Administrator |
| API tokens | `/admin/tokens` | Administrator |
| Audit trail | `/admin/audit` | Administrator |
| Download backup | `/admin/backup` | Administrator |
| Public start page | `/` | none |
| Health check | `/healthz` | none |
<!-- /pages -->

## Roles

| Role | Can do |
|---|---|
| Order desk | find prices, see lists, products and channels, but no costs, margins or warnings |
| Price editor | also costs and margins, products, drafts, import, calculation, submission and comparison |
| Price approver | also channels, settings, approval, withdrawal and published addresses |
| Administrator | also users, API tokens, audit trail, backup |

## API

Create a token under API tokens. An order desk token is enough for reading.

    TOKEN=...
    BASE=http://127.0.0.1:8142/api/v1

    # one price; "found": false means that there is none
    curl "$BASE/price?channel=TRADE&sku=BIS-01&date=2027-03-01&qty=100" -H "Authorization: Bearer $TOKEN"

    # the complete list of a channel on a day
    curl "$BASE/prices?channel=TRADE&date=2027-03-01" -H "Authorization: Bearer $TOKEN"

    # price lists and their state
    curl "$BASE/lists?channel=TRADE&state=planned" -H "Authorization: Bearer $TOKEN"

    # products with costs from the ERP, as CSV (editor token)
    curl $BASE/products -H "Authorization: Bearer $TOKEN" --data-binary @products.csv

    # a draft; people submit and approve it on the page (editor token)
    curl $BASE/lists -H "Authorization: Bearer $TOKEN" \
      -d '{"channel":"TRADE","name":"Spring","from":"2027-03-01","prices":[{"sku":"BIS-01","price":"2.10","from_qty":1}]}'

Prices are text such as `"2.10"`, so that no program rounds them. An error has the status 422 and a sentence in `error`.

<!-- endpoints -->
### All API endpoints

| Method | Address | Lowest role |
|---|---|---|
| GET | `/api/v1/price` | Order desk |
| GET | `/api/v1/prices` | Order desk |
| GET | `/api/v1/lists` | Order desk |
| POST | `/api/v1/lists` | Price editor |
| POST | `/api/v1/products` | Price editor |
<!-- /endpoints -->

## Limits

- No orders, invoices, rebates or payment terms. The price is the list price before customer rebates.
- No connection to a certain ERP or web shop is included. Use the API or CSV files.
- Tax rates and exchange rates are typed in. The application does not know the law of a country, and it does not fetch rates. The same is true for rules on reference prices or price reductions: have them checked by your own experts.
- A cost has no history of its own. Margins of old lists use the cost of today; old costs are in the history of the product.
- After a correction on the first day of a list, the price page shows only the corrected price for that day. The replaced list stays readable.
- Everybody who has the address of a published list can open it. Make a new address if it got into wrong hands.
- No email. The approver sees waiting lists on the overview.

<!-- zenvosoft -->
## Data and security

- Data is stored in the data folder. Every change is written to disk before it is confirmed, and replayed after a crash.
- Passwords are stored as salted PBKDF2-SHA256 hashes with 600,000 rounds. API tokens are stored as hashes only.
- Sign-in is blocked for a few minutes after repeated wrong passwords, and sessions end after 12 hours.
- Forms are protected against cross-site requests, and pages are sent with a content security policy.
- The server listens on this computer only until you change `ADDR`. Turn on HTTPS before you use it over a network.
- To restore the records, save the backup as `snapshot.json` in an empty data folder and start the application. Files that the application keeps outside its records, where it has any, must be copied separately.

## Project layout

    main.go                 settings and start
    internal/domain/        records, business rules and calculations
    internal/handlers/      pages, forms, CSV exports and JSON API
    internal/platform/      storage, sign-in, audit trail and web server
    ui/templates/           HTML pages
    ui/static/              styles

Build one program file with `go build -trimpath -o bin/ .`

## About Zenvosoft

[Zenvosoft](https://www.zenvosoft.com) provides engineering and technology services for small and medium
businesses, with 20+ years of experience in software, automation and IT projects. We start with the work
your team does today, agree on a measurable result, and hand over code and documentation your team can maintain.

**What we do**

- [AI engineering](https://www.zenvosoft.com/services/ai-solutions)
- [Factory automation](https://www.zenvosoft.com/services/factory-automation)
- [Custom software](https://www.zenvosoft.com/services/custom-software-development)
- [Business automation](https://www.zenvosoft.com/services/business-process-automation)
- [Cloud and DevOps](https://www.zenvosoft.com/services/cloud-devops)
- [Data and analytics](https://www.zenvosoft.com/services/data-engineering-analytics)
- [Managed IT and security](https://www.zenvosoft.com/services/managed-it-cybersecurity)
- [Digital platforms](https://www.zenvosoft.com/services/commerce-digital-platforms)
- [SEO, technical SEO and AEO](https://www.zenvosoft.com/services/seo-technical-seo-aeo)

## Contact

Do you want this application adapted to your site, connected to your machines or ERP, or installed for you?

- Contact page: https://www.zenvosoft.com/contact
- Email: [hello@zenvosoft.com](mailto:hello@zenvosoft.com)
- Website: https://www.zenvosoft.com

## Contributors

Designed, written and maintained by **Zenvosoft**.

Copyright 2026 Zenvosoft.
<!-- /zenvosoft -->
