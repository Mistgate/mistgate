package provision

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const dnsTypeCAA = 257

// DoHCAA returns the issue and issuewild values of the CAA records at exactly name (found = there is a record of any kind), through
// the same DNS-over-HTTPS API as DoHLookup (the resolver follows aliases; parents are not asked). No record and no such name are no
// error. A record that cannot be read is one: the caller must not take silence for permission.
func DoHCAA(client *http.Client) func(ctx context.Context, name string) (issue, issuewild []string, found bool, err error) {
	return func(ctx context.Context, name string) ([]string, []string, bool, error) {
		return dohCAA(ctx, client, dohEndpoint, name)
	}
}

func dohCAA(ctx context.Context, client *http.Client, endpoint, name string) (issue, issuewild []string, found bool, err error) {
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?"+url.Values{"name": {name}, "type": {"CAA"}}.Encode(), nil)
	if err != nil {
		return nil, nil, false, err
	}
	req.Header.Set("Accept", "application/dns-json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, false, fmt.Errorf("provision: DNS-over-HTTPS CAA query: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, false, fmt.Errorf("provision: DNS-over-HTTPS CAA query returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, dohMaxBody+1))
	if err != nil || len(body) > dohMaxBody {
		return nil, nil, false, errors.New("provision: DNS-over-HTTPS CAA answer cannot be read")
	}
	var answer struct {
		Status int
		Answer []struct {
			Type int
			Data string
		}
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, nil, false, errors.New("provision: DNS-over-HTTPS answer is not valid JSON")
	}
	if answer.Status == dnsNXDomain {
		return nil, nil, false, nil
	}
	if answer.Status != 0 {
		return nil, nil, false, fmt.Errorf("provision: DNS-over-HTTPS CAA query failed with DNS status %d", answer.Status)
	}
	for _, record := range answer.Answer {
		if record.Type != dnsTypeCAA {
			continue
		}
		found = true
		flags, tag, value, ok := parseCAA(record.Data)
		if !ok {
			return nil, nil, false, errors.New("provision: DNS-over-HTTPS answer holds a malformed CAA record")
		}
		switch strings.ToLower(tag) {
		case "issue":
			issue = append(issue, value)
		case "issuewild":
			issuewild = append(issuewild, value)
		case "iodef", "issuemail", "issuevmc":
		default:
			if flags&(128|1) != 0 { // a critical property nobody knows: no certificate at all
				return nil, nil, true, nil
			}
		}
	}
	return issue, issuewild, found, nil
}

// parseCAA reads the data of a CAA record as a resolver words it: `0 issue "letsencrypt.org"`, or the generic form of RFC 3597,
// `\# <length> <hex octets>`.
func parseCAA(data string) (flags uint8, tag, value string, ok bool) {
	if rest, generic := strings.CutPrefix(data, `\# `); generic {
		_, octets, _ := strings.Cut(rest, " ")
		b, err := hex.DecodeString(strings.ReplaceAll(octets, " ", ""))
		if err != nil || len(b) < 2 || len(b) < 2+int(b[1]) || b[1] == 0 {
			return 0, "", "", false
		}
		return b[0], string(b[2 : 2+int(b[1])]), string(b[2+int(b[1]):]), true
	}
	number, rest, _ := strings.Cut(data, " ")
	tag, value, found := strings.Cut(rest, " ")
	n, err := strconv.ParseUint(number, 10, 8)
	if err != nil || !found || tag == "" {
		return 0, "", "", false
	}
	return uint8(n), tag, strings.Trim(value, `"`), true
}
