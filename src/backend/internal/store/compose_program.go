package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
)

// ComposePageCompiler generates and compiles the Nexa programs of published
// pages. Version changes with the compiler, the page tags and the generator.
type ComposePageCompiler interface {
	Version() (string, error)
	Compile(ctx context.Context, pages []ComposePublishedPage, templates ComposeTemplates) ([][]byte, error)
}

// SetComposePageCompiler is called once at startup, before requests are served.
func (s *Store) SetComposePageCompiler(compiler ComposePageCompiler) { s.composeCompiler = compiler }

// compileComposePublication adds the programs to a publication. It runs without
// the state lock, because compiling takes longer than other work may wait.
func (s *Store) compileComposePublication(ctx context.Context, pub *ComposePublication) error {
	if s.composeCompiler == nil {
		return nil
	}
	version, err := s.composeCompiler.Version()
	if err != nil {
		return fmt.Errorf("Seiten konnten nicht erzeugt werden: %w", err)
	}
	programs, err := s.composeCompiler.Compile(ctx, pub.Pages, resolvedComposeTemplates(pub.Templates))
	if err != nil {
		return fmt.Errorf("Seiten konnten nicht erzeugt werden: %w", err)
	}
	if len(programs) != len(pub.Pages) {
		return errors.New("Seiten konnten nicht erzeugt werden: unvollständiges Ergebnis")
	}
	for i := range pub.Pages {
		pub.Pages[i].Program = programs[i]
	}
	pub.Compiler = version
	return nil
}

// sameComposeContent reports whether a compiled publication still matches the
// saved pages.
func sameComposeContent(a, b ComposePublication) bool {
	content := func(p ComposePublication) ComposePublication {
		p.Pages = append([]ComposePublishedPage(nil), p.Pages...)
		for i := range p.Pages {
			p.Pages[i].Program = nil
		}
		p.Compiler, p.PublishedAt, p.Revision, p.Active = "", "", 0, false
		return p
	}
	return reflect.DeepEqual(content(a), content(b))
}

// deactivateComposePublicationsLocked ends the public access of a site. Only the
// active publication keeps programs; restoring an older one compiles it again.
func (s *Store) deactivateComposePublicationsLocked(org, siteID string) {
	for i := range s.data.ComposePublications {
		pub := &s.data.ComposePublications[i]
		if pub.OrganizationID != org || pub.SiteID != siteID || !pub.Active {
			continue
		}
		pub.Active = false
		pub.Compiler = ""
		for j := range pub.Pages {
			pub.Pages[j].Program = nil
		}
	}
}

// RefreshComposePrograms compiles active publications whose programs are missing
// or come from another compiler version. A page that cannot be compiled keeps
// the program it has.
func (s *Store) RefreshComposePrograms(ctx context.Context) error {
	if s.composeCompiler == nil {
		return nil
	}
	version, err := s.composeCompiler.Version()
	if err != nil {
		return err
	}
	if err := s.mu.AcquireRead(ctx); err != nil {
		return err
	}
	outdated := []ComposePublication{}
	for _, pub := range s.data.ComposePublications {
		if pub.Active && pub.Compiler != version {
			outdated = append(outdated, cloneComposePublication(pub))
		}
	}
	s.mu.RUnlock()
	var failures []error
	for _, pub := range outdated {
		if err := s.compileComposePublication(ctx, &pub); err != nil {
			failures = append(failures, fmt.Errorf("site %s: %w", pub.SiteID, err))
			continue
		}
		if err := s.storeComposePrograms(ctx, pub); err != nil {
			failures = append(failures, fmt.Errorf("site %s: %w", pub.SiteID, err))
		}
	}
	return errors.Join(failures...)
}

func (s *Store) storeComposePrograms(ctx context.Context, compiled ComposePublication) error {
	if err := s.mu.AcquireWrite(ctx); err != nil {
		return err
	}
	defer s.mu.Unlock()
	for i := range s.data.ComposePublications {
		pub := &s.data.ComposePublications[i]
		if !pub.Active || pub.OrganizationID != compiled.OrganizationID || pub.SiteID != compiled.SiteID || pub.Revision != compiled.Revision {
			continue
		}
		before := cloneState(s.data)
		*pub = compiled
		return s.persistMutationLocked(before)
	}
	return nil // Replaced or taken offline while compiling.
}
