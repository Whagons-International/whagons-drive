package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/Whagons-International/whagons-drive/internal/protocol"
)

type DriveItem struct {
	ID         string          `json:"id"`
	Parent     string          `json:"parent"`
	Kind       string          `json:"kind"`
	Name       string          `json:"name"`
	Original   string          `json:"original"`
	Type       string          `json:"type"`
	Size       int64           `json:"size"`
	Updated    string          `json:"updated"`
	Revision   int             `json:"revision"`
	Star       bool            `json:"star"`
	Trashed    bool            `json:"trashed"`
	Shared     bool            `json:"shared"`
	URL        string          `json:"url"`
	SharedWith json.RawMessage `json:"sharedWith"`
	Alias      string          `json:"alias"`
	Color      string          `json:"color"`
	Path       string          `json:"path"`
	Visibility string          `json:"visibility"`
}
type Library struct {
	Items        []DriveItem `json:"items"`
	PartBytes    int64       `json:"partBytes"`
	MaxDriveFile int64       `json:"maxDriveFile"`
}

func (c *Client) driveRead(ctx context.Context, route string, consume func(io.Reader) error) error {
	req, err := http.NewRequestWithContext(ctx, "GET", c.endpoint.String()+"/api/drive/"+route, nil)
	if err != nil {
		return err
	}
	nonce, err := protocol.NewUUIDv7(c.now())
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", c.userAgent)
	protocol.SignRequest(req, c.privateKey, nonce, nil, c.now())
	res, err := c.transferClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return decodeAPIError(res)
	}
	return consume(res.Body)
}

func (c *Client) DriveLibrary(ctx context.Context) (Library, error) {
	var lib Library
	err := c.driveRead(ctx, "library", func(r io.Reader) error { return json.NewDecoder(r).Decode(&lib) })
	return lib, err
}

func (c *Client) DriveDownload(ctx context.Context, id string, w io.Writer) error {
	return c.driveRead(ctx, "download/"+url.PathEscape(id), func(r io.Reader) error { _, err := io.Copy(w, r); return err })
}

func (c *Client) DrivePost(ctx context.Context, route string, input, output any) error {
	data, err := json.Marshal(input)
	if err != nil {
		return err
	}
	_, err = c.doSigned(ctx, "POST", "/api/drive/"+route, data, "application/json", output)
	return err
}

// Each part is independently hashed and signed. Memory use stays bounded by
// the negotiated part size even for multi-gigabyte files.
func (c *Client) DriveUpload(ctx context.Context, lib Library, parent, name string, size int64, r io.Reader) (string, error) {
	if lib.PartBytes <= 0 || lib.PartBytes > 32<<20 || size < 0 || size > lib.MaxDriveFile || name == "." || name == ".." || strings.Contains(name, "/") {
		return "", fmt.Errorf("invalid Drive upload name, size or limits")
	}
	var result struct{ ID, ItemID string }
	send := func(route string, data []byte, out any) error {
		// A slow connection may need longer than the metadata timeout.
		transfer := *c
		transfer.httpClient = c.transferClient
		_, err := transfer.doSigned(ctx, "POST", "/api/drive/"+route, data, "application/octet-stream", out)
		return err
	}
	buf := make([]byte, min(size, lib.PartBytes))
	if size <= lib.PartBytes {
		if _, err := io.ReadFull(r, buf); err != nil {
			return "", err
		}
		if parent == "" {
			parent = "root"
		}
		err := send("upload/"+parent+"/"+url.PathEscape(name), buf, &result)
		return result.ID, err
	}
	if err := c.DrivePost(ctx, "start", map[string]any{"parent": parent, "name": name, "size": size}, &result); err != nil {
		return "", err
	}
	complete := false
	defer func() {
		if !complete {
			_ = c.DrivePost(ctx, "abort/"+result.ID, nil, nil)
		}
	}()
	var parts []json.RawMessage
	for left := size; left > 0; left -= lib.PartBytes {
		part := buf[:min(left, lib.PartBytes)]
		if _, err := io.ReadFull(r, part); err != nil {
			return "", err
		}
		var receipt json.RawMessage
		if err := send(fmt.Sprintf("put/%s/%d", result.ID, len(parts)+1), part, &receipt); err != nil {
			return "", err
		}
		parts = append(parts, receipt)
	}
	err := c.DrivePost(ctx, "finish/"+result.ID, map[string]any{"parts": parts}, nil)
	complete = err == nil
	return result.ItemID, err
}
