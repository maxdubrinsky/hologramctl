package hologram

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/maxdubrinsky/hologramctl/internal/catalog"
)

// Run sends a catalogue request. With all set, it follows links.next until the
// API stops reporting more results or maxPages is reached, concatenating the
// data arrays; the returned response then describes the combined result.
func (c *Client) Run(ctx context.Context, req *catalog.Request, all bool, maxPages int) (*Response, error) {
	var body any
	if req.Body != nil {
		body = req.Body
	}
	resp, err := c.Do(ctx, req.Method, req.Path, req.Query, body)
	if err != nil || !all || resp.Next == "" {
		return resp, err
	}

	var items []json.RawMessage
	if err := json.Unmarshal(resp.Data, &items); err != nil {
		// Only list responses can be concatenated; anything else is returned
		// as the single page it is.
		return resp, nil
	}
	if maxPages <= 0 {
		maxPages = 100
	}

	pages := 1
	next := resp.Next
	for next != "" {
		if pages >= maxPages {
			resp.Extra["truncated"] = json.RawMessage(fmt.Sprintf(`"stopped after %d pages; raise --max-pages to fetch more"`, pages))
			break
		}
		page, err := c.Do(ctx, "GET", next, nil, nil)
		if err != nil {
			return nil, fmt.Errorf("fetching page %d: %w", pages+1, err)
		}
		var more []json.RawMessage
		if err := json.Unmarshal(page.Data, &more); err != nil {
			return nil, fmt.Errorf("page %d: data is not a list", pages+1)
		}
		if len(more) == 0 {
			break
		}
		items = append(items, more...)
		pages++
		if page.Next == next {
			// The API used to hand back the same link forever; never loop on it.
			break
		}
		next = page.Next
	}

	merged, err := json.Marshal(items)
	if err != nil {
		return nil, err
	}
	resp.Data = merged
	resp.Next = ""
	delete(resp.Extra, "continues")
	delete(resp.Extra, "links")
	resp.Extra["size"] = json.RawMessage(fmt.Sprint(len(items)))
	resp.Extra["pages"] = json.RawMessage(fmt.Sprint(pages))
	return resp, nil
}
