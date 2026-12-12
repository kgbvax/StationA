// SPDX-License-Identifier: AGPL-3.0-or-later

package tokens

import (
	"slices"
	"time"
)

// MaxDevices is the most devices the store keeps. A further device pushes
// out the device with the oldest upload.
const MaxDevices = 8

// Device is the latest upload of one phone.
type Device struct {
	ID          string `json:"id"`
	Environment string `json:"environment"`
	// StartToken is the push-to-start token; empty when the phone sent none.
	StartToken string `json:"start_token,omitempty"`
	// UpdateTokens are the tokens of the Live Activities active on the phone.
	UpdateTokens []string  `json:"update_tokens,omitempty"`
	UploadedAt   time.Time `json:"uploaded_at"`
}

// Store holds the tokens of the known devices. It does no file I/O: the
// engine owns it, changes it only on its own goroutine, and saves it as part
// of its JSON state file.
type Store struct {
	Devices []Device `json:"devices"`
}

// Apply stores a validated upload. An upload from a known device replaces
// its entry. When this adds a device beyond MaxDevices, the device with the
// oldest upload time is removed.
func (s *Store) Apply(u Upload, now time.Time) {
	d := Device{
		ID:           u.DeviceID,
		Environment:  u.Environment,
		StartToken:   u.PushToStartToken,
		UpdateTokens: slices.Clone(u.UpdateTokens),
		UploadedAt:   now,
	}
	for i := range s.Devices {
		if s.Devices[i].ID == d.ID {
			s.Devices[i] = d
			return
		}
	}
	s.Devices = append(s.Devices, d)
	for len(s.Devices) > MaxDevices {
		oldest := 0
		for i := range s.Devices {
			if s.Devices[i].UploadedAt.Before(s.Devices[oldest].UploadedAt) {
				oldest = i
			}
		}
		s.Devices = slices.Delete(s.Devices, oldest, oldest+1)
	}
}

// RemoveToken removes tok wherever it is stored, as a start or an update
// token. Call it when APNs reports the token gone.
func (s *Store) RemoveToken(tok string) {
	for i := range s.Devices {
		d := &s.Devices[i]
		if d.StartToken == tok {
			d.StartToken = ""
		}
		d.UpdateTokens = slices.DeleteFunc(d.UpdateTokens, func(t string) bool { return t == tok })
	}
}

// StartTokens returns the push-to-start tokens of all devices.
func (s *Store) StartTokens() []string {
	var out []string
	for _, d := range s.Devices {
		if d.StartToken != "" {
			out = append(out, d.StartToken)
		}
	}
	return out
}

// UpdateTokens returns the update tokens of all devices.
func (s *Store) UpdateTokens() []string {
	var out []string
	for _, d := range s.Devices {
		out = append(out, d.UpdateTokens...)
	}
	return out
}

// ClearUpdateTokens drops all update tokens. Call it after a card ends,
// because the update tokens of an ended card are dead.
func (s *Store) ClearUpdateTokens() {
	for i := range s.Devices {
		s.Devices[i].UpdateTokens = nil
	}
}

// Counts returns the number of devices, start tokens, and update tokens.
func (s *Store) Counts() (devices, startTokens, updateTokens int) {
	return len(s.Devices), len(s.StartTokens()), len(s.UpdateTokens())
}
