Fixtures of the IP region sources: one file per source, the answer of the real service, taken on 2026-12-16 (`ip2location_io`
on 2026-12-17, from a machine in Malaysia, so its country is `MY`).

Format: `HTTP <status>`, header lines, a blank line, the body. `X-Final-URL` names the URL the answer came from (after redirects).

What was changed in the real answers, and nothing else:
- the address of the machine they were taken on is `203.0.113.77` (the documentation range);
- its city, region, coordinates, postal code, ISP and AS names and numbers are `x`, `0` or `AS0`;
- tokens (Ookla's `clientAuth`) and the list of nearby servers are removed;
- the big pages (Google, YouTube, Bing, Steam, Reddit, Netflix) are cut to the text around the marker the parser reads, `...` marks the cut.

The answers are those of a country where every service works, so they show the "yes" side of the flags. The refusals (a captcha, a region
wall, a network block) are written in `parse_test.go` from what these services are known to say; a source whose answer changes
becomes `parser_broken` and is switched off from the panel (`sources` of the command) until an agent release fixes it.

Left out for want of a keyless answer that can be read: ipapi.is (its free "me" answer names the country in words, "Turkey", and says nothing of
proxies; a table of names would be a source of errors), Spotify (country and sign-up need a key or an e-mail address), Netflix has no country, only the catalogue.
