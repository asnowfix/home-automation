package script

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/asnowfix/home-automation/pkg/shelly/types"
	"io/fs"
	"reflect"
	"strconv"

	"github.com/tdewolff/minify/v2"
	mjs "github.com/tdewolff/minify/v2/js"
)

var scripts fs.FS

// errNoScripts is returned when a script is requested by name but the caller of
// Init supplied no embedded scripts filesystem (a library user, not myhome).
var errNoScripts = errors.New("no embedded scripts filesystem was given to script.Init")

// Package logger is declared in ops.go

// setFS sets the filesystem to use for reading script files
func setFS(scriptsFS fs.FS) {
	scripts = scriptsFS
}

// ReadEmbeddedFile reads an embedded script file by name
func ReadEmbeddedFile(name string) ([]byte, error) {
	if scripts == nil {
		return nil, errNoScripts
	}
	return fs.ReadFile(scripts, name)
}

func ListAvailable() ([]string, error) {
	if scripts == nil {
		return nil, errNoScripts
	}
	dir, err := fs.ReadDir(scripts, ".")
	if err != nil {
		log.Error(err, "Unable to list embedded scripts")
		return nil, err
	}

	scripts := make([]string, 0)
	for _, entry := range dir {
		if !entry.IsDir() {
			scripts = append(scripts, entry.Name())
		}
	}

	return scripts, nil
}

// jsMinifierVersion pins the tdewolff minifier to ES5 (2009) so it can never
// emit constructs the Shelly Espruino engine can't parse — e.g. optional
// catch binding (`catch {}`, ES2019) or template literals with interpolation
// (ES2015). See CLAUDE.md's "Never empty catch blocks" rule: without this,
// the minifier silently turns a safe `catch (e) {}` into `catch {}`, which is
// a syntax error on-device.
const jsMinifierVersion = 2009

func minifyJS(src []byte) ([]byte, error) {
	m := minify.New()
	m.Add("text/javascript", &mjs.Minifier{Version: jsMinifierVersion})
	var out bytes.Buffer
	if err := m.Minify("text/javascript", &out, bytes.NewReader(src)); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Minify minifies JavaScript source. It is exported so tests can verify
// minify-safety (e.g. that catch blocks survive minification) before running a
// script through the goja harness.
func Minify(src []byte) ([]byte, error) {
	return minifyJS(src)
}

// downgradeTemplates converts ES6 template literals without interpolations (${...})
// into normal double-quoted strings with escaped newlines and quotes. This helps
// older JS engines that don't support backtick template strings.
func downgradeTemplates(src []byte) []byte {
	out := make([]byte, 0, len(src))
	inStr := false
	strQuote := byte(0)
	esc := false
	inLineComment := false
	inBlockComment := false

	for i := 0; i < len(src); i++ {
		b := src[i]

		// Handle existing string/comment contexts
		if inStr {
			out = append(out, b)
			if esc {
				esc = false
			} else if b == '\\' {
				esc = true
			} else if b == strQuote {
				inStr = false
			}
			continue
		}
		if inLineComment {
			out = append(out, b)
			if b == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			out = append(out, b)
			if b == '*' && i+1 < len(src) && src[i+1] == '/' {
				out = append(out, '/')
				i++
				inBlockComment = false
			}
			continue
		}

		// Entering comment?
		if b == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				inLineComment = true
				out = append(out, b, src[i+1])
				i++
				continue
			} else if src[i+1] == '*' {
				inBlockComment = true
				out = append(out, b, src[i+1])
				i++
				continue
			}
		}

		// Entering normal quote string?
		if b == '\'' || b == '"' {
			inStr = true
			strQuote = b
			out = append(out, b)
			continue
		}

		// Handle template literal starting with backtick
		if b == '`' {
			// Scan until matching backtick; if we see an interpolation (${), abort conversion
			j := i + 1
			hasInterp := false
			esc2 := false
			for ; j < len(src); j++ {
				c := src[j]
				if esc2 {
					esc2 = false
					continue
				}
				if c == '\\' {
					esc2 = true
					continue
				}
				if c == '$' && j+1 < len(src) && src[j+1] == '{' {
					hasInterp = true
					break
				}
				if c == '`' {
					break
				}
			}
			if j < len(src) && src[j] == '`' && !hasInterp {
				// Convert content src[i+1:j] to a quoted string
				out = append(out, '"')
				for k := i + 1; k < j; k++ {
					ch := src[k]
					switch ch {
					case '\\':
						out = append(out, '\\', '\\')
					case '"':
						out = append(out, '\\', '"')
					case '\n':
						out = append(out, '\\', 'n')
					case '\r':
						out = append(out, '\\', 'r')
					case '\t':
						out = append(out, '\\', 't')
					default:
						out = append(out, ch)
					}
				}
				out = append(out, '"')
				i = j // skip to closing backtick
				continue
			}
			// Otherwise, emit as-is and continue
			out = append(out, b)
			continue
		}

		// Default
		out = append(out, b)
	}

	return out
}

func ListLoaded(ctx context.Context, via types.Channel, device types.Device) ([]Status, error) {
	out, err := device.CallE(ctx, via, string(List), nil)
	if err != nil {
		log.Error(err, "Unable to list scripts")
		return nil, err
	}
	return out.(*ListResponse).Scripts, nil
}

func isLoaded(ctx context.Context, via types.Channel, device types.Device, name string) (uint32, error) {
	id, err := strconv.Atoi(name)
	if err == nil {
		return uint32(id), nil
	}

	loaded, err := ListLoaded(ctx, via, device)
	if err != nil {
		return 0, err
	}

	for _, l := range loaded {
		if l.Name == name {
			return uint32(l.Id), nil
		}
		if id != 0 && l.Id == uint32(id) {
			return uint32(l.Id), nil
		}
	}

	return 0, fmt.Errorf("script not found: name=%v id=%v", name, id)
}

func ScriptStatus(ctx context.Context, device types.Device, via types.Channel, name string) (*Status, error) {
	id, err := isLoaded(ctx, via, device, name)
	if err != nil {
		return nil, err
	}
	out, err := device.CallE(ctx, via, string(GetStatus), &StatusStartStopDeleteRequest{Id: id})
	if err != nil {
		log.Error(err, "Unable to get script status", "id", id, "name", name)
		return nil, err
	}
	status, ok := out.(*Status)
	if !ok {
		err := fmt.Errorf("unexpected format '%v' (failed to cast response into script.Status)", reflect.TypeOf(out))
		log.Error(err, "Unable to get script status", "id", id, "name", name)
		return nil, err
	}
	return status, nil
}

func DeviceStatus(ctx context.Context, device types.Device, via types.Channel) ([]Status, error) {
	available, err := ListAvailable()
	if err != nil {
		return nil, err
	}

	loaded, err := ListLoaded(ctx, via, device)
	if err != nil {
		return nil, err
	}

	status := make([]Status, 0)

	for _, l := range loaded {
		s := Status{
			Id:      l.Id,
			Name:    l.Name,
			Running: l.Running,
			Manual:  true,
		}
		for _, name := range available {
			if l.Name == name {
				s.Manual = false
				break
			}
		}
		status = append(status, s)
	}

	return status, nil
}

func StartStopDelete(ctx context.Context, via types.Channel, device types.Device, name string, operation Verb) (any, error) {
	id, err := isLoaded(ctx, via, device, name)
	if err != nil {
		log.Error(err, "Did not find loaded script", "name", name)
		return nil, err
	}

	out, err := device.CallE(ctx, via, string(operation), &StatusStartStopDeleteRequest{Id: id})
	if err != nil {
		log.Error(err, "Unable to run on script", "id", id, "operation", operation)
		return nil, err
	}
	return out, nil
}

func EnableDisable(ctx context.Context, via types.Channel, device types.Device, name string, enable bool) (any, error) {
	id, err := isLoaded(ctx, via, device, name)
	if err != nil {
		log.Error(err, "Did not find loaded script", "name", name)
		return nil, err
	}
	out, err := device.CallE(ctx, via, string(SetConfig), &ConfigurationRequest{
		Id: id,
		Configuration: Configuration{
			Id:     id,
			Name:   name,
			Enable: enable,
		},
	})
	if err != nil {
		log.Error(err, "Unable to configure script", "id", id, "name", name)
		return nil, err
	}
	return out, nil
}

func Download(ctx context.Context, via types.Channel, device types.Device, name string, id uint32) (string, error) {
	out, err := device.CallE(ctx, via, string(GetCode), &GetCodeRequest{
		Id: id,
	})
	if err != nil {
		log.Error(err, "Unable to get code", "id", id, "name", name)
		return "", err
	}
	res, ok := out.(*GetCodeResponse)
	if !ok {
		return "", fmt.Errorf("unexpected format '%v' (failed to cast response)", reflect.TypeOf(out))
	}
	return res.Data, nil
}

// PostUploadConfigError reports that the chunked code transfer completed —
// every PutCode chunk was sent and acknowledged, so the script's code is on
// the device — but the follow-up Script.SetConfig call (which enables the
// script for autostart) did not get a confirmed response. This is a
// confirmation gap, not an upload failure: see issue #428, where a device
// that goes briefly unresponsive right after the last chunk turned a
// successful upload into a reported failure.
//
// Id is still populated so a caller can act on the script it just uploaded
// (e.g. retry just the confirmation) instead of treating the id as unknown.
type PostUploadConfigError struct {
	Id  uint32
	Err error
}

func (e *PostUploadConfigError) Error() string {
	return fmt.Sprintf("script code uploaded (id %d) but enabling it did not confirm: %v", e.Id, e.Err)
}

func (e *PostUploadConfigError) Unwrap() error { return e.Err }

// For MyHome-specific version tracking, use internal/myhome/shelly/script.UploadWithVersion instead
func Upload(ctx context.Context, via types.Channel, device types.Device, name string, code []byte, minify bool) (uint32, error) {
	var err error

	if len(code) == 0 {
		if scripts == nil {
			return 0, errNoScripts
		}
		code, err = fs.ReadFile(scripts, name)
		if err != nil {
			log.Error(err, "Unknown script", "name", name, "device", device.Name())
			return 0, err
		}
	}

	id, err := doUpload(ctx, via, device, name, code, minify)
	if err != nil {
		// Preserve id: a *PostUploadConfigError carries the id of a script
		// whose code is confirmed on the device, so callers that check for it
		// (see internal/myhome/shelly/script.UploadWithVersionDetailed) need
		// it rather than a bare 0.
		return id, err
	}
	return id, nil
}

// PrepareCode returns the exact bytes doUpload sends to the device for src:
// src as is when minify is false, otherwise minified with template literals
// downgraded. It is the single definition of that transformation, so callers
// that must predict what is installed (the version-marker backfill, #897)
// cannot drift from the uploader.
func PrepareCode(src []byte, minify bool) ([]byte, error) {
	if !minify {
		return src, nil
	}
	origLen := len(src)
	minified, err := minifyJS(src)
	if err != nil {
		return nil, err
	}
	out := downgradeTemplates(minified)
	log.Info("Prepared script", "from", origLen, "minified", len(minified), "to", len(out))
	return out, nil
}

func doUpload(ctx context.Context, via types.Channel, device types.Device, name string, buf []byte, minify bool) (uint32, error) {
	// Minify before splitting and uploading (only if requested)
	buf, err := PrepareCode(buf, minify)
	if err != nil {
		log.Error(err, "Minify failed", "name", name)
		return 0, err
	}

	// Reject before any RPC is attempted: the device will refuse a script
	// over MaxSourceBytes anyway (out_of_codespace), but only after chunks
	// have already gone out, and that failure can be as unclear as a bare
	// RPC error. Catching it here — ahead of isLoaded/Create/Stop/PutCode —
	// covers every caller of doUpload, not just the `--no-minify` CLI path.
	// See issue #553.
	if err := checkSourceLength(name, buf, minify); err != nil {
		return 0, err
	}

	id, err := isLoaded(ctx, via, device, name)
	if err != nil {
		// Script not loaded: create a new one
		out, err := device.CallE(ctx, via, string(Create), &Configuration{
			Name:   name,
			Enable: true,
		})
		if err != nil {
			return 0, err
		}
		status, ok := out.(*Status)
		if !ok {
			return 0, fmt.Errorf("unexpected format (failed to cast status)")
		}

		id = status.Id
		log.Info("Created script", "name", name, "id", id)
	} else {
		// script loaded: stop it, in case it is running
		out, err := device.CallE(ctx, via, Stop.String(), &StatusStartStopDeleteRequest{Id: id})
		if err != nil {
			log.Error(err, "Unable to stop script", "id", id, "name", name, "device", device.Name())
			return 0, err
		}
		log.Info("Stopped script", "name", name, "id", id, "out", out)
	}

	// Upload in chunks of at most 2048 bytes, cut on UTF-8 rune boundaries
	// (never bisecting a multi-byte character — see issue #423).
	const chunkSize = 2048
	appendFlag := false // first chunk is a replacement
	offset := 0
	for i, chunk := range SplitChunks(buf, chunkSize) {
		out, err := device.CallE(ctx, via, string(PutCode), &PutCodeRequest{
			Id:     id,
			Code:   string(chunk),
			Append: appendFlag,
		})
		if err != nil {
			log.Error(err, "Unable to upload script", "id", id, "name", name, "chunk", i, "offset", offset, "device", device.Name())
			return 0, err
		}
		log.Info("Uploaded script chunk", "name", name, "id", id, "chunk", i, "offset", offset, "out", out)
		appendFlag = true
		offset += len(chunk)
	}
	log.Info("Uploaded script", "name", name, "id", id, "device", device.Name())

	// enable: auto-start at next reboot
	out, err := device.CallE(ctx, via, string(SetConfig), &ConfigurationRequest{
		Id: id,
		Configuration: Configuration{
			Id:     id,
			Enable: true,
		},
	})
	if err != nil {
		// Every chunk above was acknowledged, so the code is on the device;
		// only this housekeeping call did not confirm. Report it as such
		// (see PostUploadConfigError) instead of as an upload failure.
		log.Error(err, "Script code uploaded but enabling it did not confirm", "id", id, "name", name, "device", device.Name())
		return id, &PostUploadConfigError{Id: id, Err: err}
	}
	log.Info("Configured script", "name", name, "id", id, "out", out)

	return id, nil
}
