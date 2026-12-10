// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"
)

// The bytes half of a no-mount job (proposal §2 PR 4, §3 "No mount"): the original comes down into the lease's work
// folder with Range, so a download that dropped goes on where it stopped, and the result goes up the same way, a
// part at a time, from the offset the server already has. Both calls renew the lease on the server, so a long
// transfer keeps the job.

// transferRetries is how often a transfer that dropped starts again from what it already has before the job is left
// to its lease to put back.
const transferRetries = 5

// transferWait is the pause between a dropped transfer and the next try. A test shortens it.
var transferWait = time.Second

// transferError is the server refusing a transfer call, with the wire's own code: a 409 here may be the offset the
// part already has rather than a lease that went.
type transferError struct {
	Status  int
	Code    string
	Message string
}

func (e *transferError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("the server answered %d", e.Status)
}

// permanent says whether asking again cannot help: a 4xx the server will answer the same way. The wire's own races
// are not permanent — a 409 (the offset moved under the call), 408 and 429 (try later) — nor is a part past its room,
// which has its own answer. 5xx and a dropped connection are the server's trouble, and the lease puts the job back.
func (e *transferError) permanent() bool {
	switch {
	case e.Status < 400 || e.Status >= 500:
		return false
	case e.Status == http.StatusRequestTimeout, e.Status == http.StatusConflict, e.Status == http.StatusTooManyRequests:
		return false
	case e.Code == "too_large":
		return false
	}
	return true
}

// transferHTTP is the client the bytes calls use. A large file takes longer than a JSON call, so there is no
// whole-request timeout; the run's context ends a transfer whose lease went.
func (c *Client) transferHTTP() *http.Client {
	if c.HTTP != nil {
		return &http.Client{Transport: c.HTTP.Transport, CheckRedirect: c.HTTP.CheckRedirect, Jar: c.HTTP.Jar}
	}
	return &http.Client{}
}

// changedError is an original whose bytes on the server are not the size the claim named: the file changed after its
// scan, so the same answer comes back on every try. It is not asked again.
type changedError struct{ Have, Want int64 }

func (e *changedError) Error() string {
	return fmt.Sprintf("the original is %d bytes on the server but the scan recorded %d", e.Have, e.Want)
}

// download fetches the original to dest, going on from what is already there after a drop. It answers ErrLeaseGone
// when the job went back to the queue, and the last trouble after its retries are spent.
func (c *Client) download(ctx context.Context, job ClaimedJob, dest string) error {
	base, err := baseURL(c.Address)
	if err != nil {
		return err
	}
	url := base + job.Transfer.File
	var last error
	for try := 0; try <= transferRetries; try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(transferWait):
			}
		}
		err := c.downloadOnce(ctx, url, dest, job.Size)
		var refused *transferError
		var changed *changedError
		switch {
		case err == nil:
			return nil
		case errors.Is(err, ErrLeaseGone), errors.Is(err, ErrWorkerRemoved), ctx.Err() != nil:
			return err
		case errors.As(err, &refused) && refused.permanent():
			return err // the same answer every time: the job ends rather than circling
		case errors.As(err, &changed):
			return err // the file changed since its scan: the same bytes every time
		}
		last = err
	}
	return last
}

// downloadOnce asks the file call for what the machine does not have yet. A Range from the bytes on disk means a
// dropped download goes on instead of starting again; what arrived before a drop stays, so the next try asks from
// there.
func (c *Client) downloadOnce(ctx context.Context, url, dest string, want int64) error {
	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	have := st.Size()
	if want > 0 && have > want {
		// More than the whole file: not a prefix of this download, so it starts again.
		if err := f.Truncate(0); err != nil {
			return err
		}
		have = 0
	}
	if want > 0 && have == want {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("X-SYP-Worker", c.protocol())
	if have > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(have, 10)+"-")
	}
	res, err := c.transferHTTP().Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusOK:
		// The whole file: nothing here to go on from.
		if err := f.Truncate(0); err != nil {
			return err
		}
		have = 0
	case res.StatusCode == http.StatusPartialContent:
		// The body goes on from what is here.
	case res.StatusCode == http.StatusRequestedRangeNotSatisfiable:
		if want > 0 && have == want {
			return nil // the whole file was already here
		}
		if want > 0 {
			// The server has no bytes past what is here, and what is here is not the claimed size: the file is not the
			// one that was scanned, and a resume cannot make it so.
			return &changedError{Have: have, Want: want}
		}
		return fmt.Errorf("the server has no bytes after %d", have)
	default:
		return transferRefusal(res)
	}
	if _, err := f.Seek(have, io.SeekStart); err != nil {
		return err
	}
	n, cerr := io.Copy(f, res.Body)
	have += n
	if cerr != nil {
		return cerr // what arrived stays: the next try asks from its own size
	}
	if want > 0 && have > want {
		// More bytes than the scan recorded: the file grew since it was scanned. A short copy is a drop, and the next
		// try goes on from what is here.
		return &changedError{Have: have, Want: want}
	}
	if want > 0 && have != want {
		return fmt.Errorf("the download stopped at %d of %d bytes", have, want)
	}
	return nil
}

// uploadPart sends one part of the result: the video, or a subtitle by its index. It heads the part for the offset
// the server already has and puts the rest from there, so an upload that dropped goes on rather than starting over.
// A part past the room the server keeps answers a transferError whose code is too_large; the run is then not
// smaller and the original is kept.
func (c *Client) uploadPart(ctx context.Context, job ClaimedJob, file, part string, index int) error {
	base, err := baseURL(c.Address)
	if err != nil {
		return err
	}
	url := base + job.Transfer.Upload
	if part == "video" {
		url += "?part=video"
	} else {
		url += "?part=sub&index=" + strconv.Itoa(index)
	}
	var last error
	for try := 0; try <= transferRetries; try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(transferWait):
			}
		}
		err := c.uploadOnce(ctx, url, file)
		var refused *transferError
		switch {
		case err == nil:
			return nil
		case errors.Is(err, ErrLeaseGone), errors.Is(err, ErrWorkerRemoved), ctx.Err() != nil:
			return err
		case errors.As(err, &refused) && (refused.Code == "too_large" || refused.permanent()):
			return err // the room is gone, or the answer will not change: asking again cannot help
		}
		last = err
	}
	return last
}

// uploadOnce sends what the server does not have of one part, from the offset it answers.
func (c *Client) uploadOnce(ctx context.Context, url, file string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	size := st.Size()
	have, err := c.uploadOffset(ctx, url)
	if err != nil {
		return err
	}
	if have > size {
		return fmt.Errorf("the server has %d bytes of a %d-byte part", have, size)
	}
	if have == size {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, io.NewSectionReader(f, have, size-have))
	if err != nil {
		return err
	}
	req.ContentLength = size - have
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("X-SYP-Worker", c.protocol())
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Upload-Offset", strconv.FormatInt(have, 10))
	res, err := c.transferHTTP().Do(req)
	if err != nil {
		return err
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return transferRefusal(res)
	}
	defer res.Body.Close()
	var answer struct {
		Bytes int64 `json:"bytes"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&answer)
	if answer.Bytes < size {
		return fmt.Errorf("the server took %d of %d bytes", answer.Bytes, size)
	}
	return nil
}

// uploadOffset asks the part how many bytes it already has.
func (c *Client) uploadOffset(ctx context.Context, url string) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("X-SYP-Worker", c.protocol())
	res, err := c.transferHTTP().Do(req)
	if err != nil {
		return 0, err
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return 0, transferRefusal(res)
	}
	res.Body.Close()
	have, err := strconv.ParseInt(res.Header.Get("Upload-Offset"), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("the server did not say how much of the part it has")
	}
	return have, nil
}

// transferRefusal reads a refused transfer call's body: the wire's code and sentence. A lease that went is
// ErrLeaseGone, as on every other call.
func transferRefusal(res *http.Response) error {
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<16))
	var we wireError
	if json.Unmarshal(body, &we) == nil {
		if we.Error.Code == "lease_gone" {
			return ErrLeaseGone
		}
		if we.Error.Code == "worker_removed" {
			return removedFrom(we)
		}
		return &transferError{Status: res.StatusCode, Code: we.Error.Code, Message: we.Error.Message}
	}
	if res.StatusCode == http.StatusConflict {
		return ErrLeaseGone
	}
	return &transferError{Status: res.StatusCode}
}
