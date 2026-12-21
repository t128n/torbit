package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type credentialKind int

const (
	credentialSession credentialKind = iota
	credentialAPI
)

// credential is an Orbit session cookie or API token used only for enrollment
// and revocation.
type credential struct {
	kind  credentialKind
	value string
}

func (c credential) headers(server string) map[string]string {
	h := map[string]string{"Accept": "application/json"}
	if u, err := url.Parse(server); err == nil && u.Host != "" {
		h["Origin"] = u.Scheme + "://" + u.Host
	}
	if c.kind == credentialAPI {
		h["Authorization"] = "Bearer " + c.value
	} else {
		h["Cookie"] = "__Host-orbit_session=" + c.value
	}
	return h
}

type enrollResponse struct {
	ID      *string `json:"id"`
	Address *string `json:"address"`
	Name    *string `json:"name"`
}

func enroll(h *httpClient, keys *fileKeyStore, server, workspaceID string, name *string, cred credential, force bool) (*Config, error) {
	if err := assertServerURL(server); err != nil {
		return nil, err
	}
	defaultName := os.Getenv("COMPUTERNAME")
	if defaultName == "" {
		defaultName = os.Getenv("HOSTNAME")
	}
	if defaultName == "" {
		defaultName = "Outlook bridge"
	}
	devName := defaultName
	if name != nil && *name != "" {
		devName = *name
	}
	devName = truncateRunes(devName, 80)

	if cfg, err := readConfig(); err != nil {
		return nil, err
	} else if cfg != nil && !force {
		return nil, fmt.Errorf("this computer is already enrolled; use --force to enroll again")
	}

	keyName := "Torbit-Bridge-" + uuidSimple()
	created, err := keys.create(keyName)
	if err != nil {
		return nil, err
	}

	serverClean := strings.TrimRight(server, "/")
	payload, err := json.Marshal(map[string]string{
		"name":       devName,
		"public_key": created.spkiBase64,
	})
	if err != nil {
		_ = keys.delete(keyName)
		return nil, err
	}
	rep := h.request(http.MethodPost, serverClean+"/api/v1/workspaces/"+url.PathEscape(workspaceID)+"/mail/bridge/devices", cred.headers(serverClean), "application/json", payload)
	if rep.status != 201 {
		_ = keys.delete(keyName)
		switch rep.status {
		case 401, 403:
			return nil, fmt.Errorf("Orbit did not accept the credential. Sign in again and use a fresh session token")
		case 404:
			return nil, fmt.Errorf("Orbit answered 404. Check the workspace id and that the bridge is turned on for this server")
		case 0:
			return nil, fmt.Errorf("could not reach Orbit (%v)", errorText(rep.err))
		default:
			return nil, fmt.Errorf("enrollment failed with status %d", rep.status)
		}
	}

	var dev enrollResponse
	if err := json.Unmarshal([]byte(rep.body), &dev); err != nil || dev.ID == nil || *dev.ID == "" {
		_ = keys.delete(keyName)
		return nil, fmt.Errorf("Orbit answered with an unexpected enrollment response")
	}
	address := ""
	if dev.Address != nil {
		address = *dev.Address
	}
	storedName := devName
	if dev.Name != nil {
		storedName = *dev.Name
	}
	cfg := &Config{
		Server:      serverClean,
		WorkspaceID: workspaceID,
		DeviceID:    *dev.ID,
		Address:     address,
		DeviceName:  storedName,
		KeyName:     keyName,
		KeyProvider: created.provider,
		EnrolledAt:  fmtTime(time.Now()),
	}
	if err := writeConfig(cfg); err != nil {
		_ = keys.delete(keyName)
		return nil, err
	}

	if force {
		_ = updateState(func(st *State) {
			var oldest *time.Time
			for id, rec := range st.Items {
				drop := rec.Outcome == OutcomeSkipped && (rec.Status == 401 || rec.Status == 404)
				if drop {
					if t := parseTime(rec.Received); t != nil {
						if oldest == nil || t.Before(*oldest) {
							oldest = t
						}
					}
					delete(st.Items, id)
				}
			}
			cursor := parseTime(st.Cursor)
			if cursor != nil && oldest != nil && cursor.After(*oldest) {
				st.Cursor = stringPtr(fmtTime(*oldest))
			}
		})
	}

	logf("enrolled device %s (%s)", cfg.DeviceID, cfg.KeyProvider)
	return cfg, nil
}

func revoke(h *httpClient, keys *fileKeyStore, cred *credential, localOnly bool) error {
	cfg, err := readConfig()
	if err != nil {
		return err
	}
	if cfg == nil {
		return fmt.Errorf("this computer is not enrolled")
	}
	if !localOnly {
		if cred == nil {
			return fmt.Errorf("a credential is needed to revoke in Orbit; or use --local-only")
		}
		if err := assertServerURL(cfg.Server); err != nil {
			return err
		}
		endpoint := fmt.Sprintf("%s/api/v1/workspaces/%s/mail/bridge/devices/%s", strings.TrimRight(cfg.Server, "/"), cfg.WorkspaceID, cfg.DeviceID)
		rep := h.request(http.MethodDelete, endpoint, cred.headers(cfg.Server), "", nil)
		switch rep.status {
		case 200, 204:
		case 401, 403:
			return fmt.Errorf("Orbit did not accept the credential.")
		case 404:
			return fmt.Errorf("Orbit does not know this device; use --local-only to remove local data.")
		case 0:
			return fmt.Errorf("could not reach Orbit (%v)", errorText(rep.err))
		default:
			return fmt.Errorf("revoke failed with status %d", rep.status)
		}
	}
	_ = keys.delete(cfg.KeyName)
	if dir, err := configDir(); err == nil {
		_ = os.Remove(dir + string(os.PathSeparator) + "config.json")
	}
	if dir, err := dataDir(); err == nil {
		_ = os.Remove(dir + string(os.PathSeparator) + "state.json")
	}
	logf("revoked device %s; local key, config and state removed", cfg.DeviceID)
	return nil
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
