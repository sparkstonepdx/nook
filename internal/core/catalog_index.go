package core

import (
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/sparkstonepdx/nook/internal/update"
)

// index.json, as catalog-build writes it and servers read it. Entries are read one at a time, so one this nook can't
// read is left out without taking the rest of the catalog with it.
//
// An entry that names the oldest nook it works on ("nook": "1.64.0") is published as its listing, what the store shows
// about any app, with the whole entry under "full". An older nook reads only the listing, which keeps to fields it
// knows. Nooks from before this read the listing too, and skip it, since it has no binary.

type catalogIndex struct {
	Generated string             `json:"generated"`
	Apps      []json.RawMessage  `json:"apps"`
	Repos     map[string]AptRepo `json:"repos,omitempty"`
}

type indexEntry struct {
	CatalogApp
	Full json.RawMessage `json:"full,omitempty"`
}

var nookVersionRE = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// nookIsAtLeast says whether the running nook is version or newer. A build with no version of its own counts.
func nookIsAtLeast(version string) bool {
	return update.Version == "dev" || !update.Newer(version, update.Version)
}

func (a CatalogApp) listing() CatalogApp {
	return CatalogApp{
		ID: a.ID, Name: a.Name, Description: a.Description, Homepage: a.Homepage, Repo: a.Repo, Icon: a.Icon,
		Screenshots: a.Screenshots, License: a.License, Version: a.Version, Kind: a.Kind, Nook: a.Nook,
		Experimental: a.Experimental,
	}
}

func (a CatalogApp) newerNookError() error {
	return fmt.Errorf("%s needs nook %s or newer, and this server runs %s: update nook first", a.Name, a.Nook, update.Version)
}

// EncodeCatalog is a catalog as its index.json.
func EncodeCatalog(c Catalog) ([]byte, error) {
	index := catalogIndex{Generated: c.Generated, Repos: c.Repos}
	for _, a := range c.Apps {
		entry := indexEntry{CatalogApp: a}
		if a.Nook != "" {
			full, err := json.Marshal(a)
			if err != nil {
				return nil, err
			}
			entry = indexEntry{CatalogApp: a.listing(), Full: full}
		}
		encoded, err := json.Marshal(entry)
		if err != nil {
			return nil, err
		}
		index.Apps = append(index.Apps, encoded)
	}
	return json.MarshalIndent(index, "", "  ")
}

// decodeCatalog reads the index.json of the catalog s, leaving out entries that can't be read or used.
func decodeCatalog(s CatalogSource, data []byte) (*Catalog, error) {
	var index catalogIndex
	if err := json.Unmarshal(data, &index); err != nil {
		return nil, err
	}
	c := &Catalog{Generated: index.Generated, Repos: index.Repos}
	for _, encoded := range index.Apps {
		a, err := decodeEntry(encoded)
		if err != nil {
			continue
		}
		if a.Apt != nil && !s.Official() {
			continue // apt runs package scripts as root: official catalog only (#42)
		}
		if a.Apt != nil && a.Apt.Repo != "" {
			if r, found := c.Repos[a.Apt.Repo]; !found || r.check() != nil {
				continue
			}
		}
		a.Catalog, a.CatalogName, a.Official = s.ID, s.Name, s.Official()
		c.Apps = append(c.Apps, a)
	}
	return c, nil
}

// decodeEntry reads and checks one entry: only its listing, when it needs a newer nook than this one.
func decodeEntry(encoded json.RawMessage) (CatalogApp, error) {
	var entry indexEntry
	if err := json.Unmarshal(encoded, &entry); err != nil {
		return CatalogApp{}, err
	}
	a := entry.CatalogApp
	if a.Nook != "" && nookVersionRE.MatchString(a.Nook) && !nookIsAtLeast(a.Nook) {
		a = a.listing()
		a.NeedsNewerNook = true
		return a, a.checkListing()
	}
	if len(entry.Full) > 0 {
		a = CatalogApp{}
		if err := json.Unmarshal(entry.Full, &a); err != nil {
			return CatalogApp{}, err
		}
	}
	a.NeedsNewerNook = false
	return a, a.check()
}
