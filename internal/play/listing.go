package play

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"ella.to/relix/internal/images"
)

// The store listing lives in the project, so it is reviewed like code and
// sent with a release or on its own:
//
//	<listing>/
//	├── listing/<language>/title.txt              30 characters at most
//	├── listing/<language>/short-description.txt  80
//	├── listing/<language>/full-description.txt   4000
//	├── icon-512.png                              512×512
//	├── feature-graphic.png                       1024×500
//	├── phone/*.png                               2 to 8, in name order
//	├── tablet-7/*.png                            optional
//	└── tablet-10/*.png                           optional
//
// Every image goes as an 8-bit RGB PNG, which Play requires. An image set
// Play already has (the same pictures in the same order) is left alone,
// so an unchanged listing doesn't go back to review for nothing.
//
// The API can't fill in Data safety, the content rating, App access,
// target audience or ads: those stay in the Play Console.

// Text is one language's listing.
type Text struct {
	Language         string `json:"language"`
	Title            string `json:"title"`
	ShortDescription string `json:"shortDescription"`
	FullDescription  string `json:"fullDescription"`
}

// ReadText reads a language's texts and checks Play's limits.
func ReadText(dir, lang string) (Text, error) {
	d := filepath.Join(dir, "listing", lang)
	read := func(name string, limit int) (string, error) {
		b, err := os.ReadFile(filepath.Join(d, name))
		if err != nil {
			return "", err
		}
		s := strings.TrimSpace(strings.ReplaceAll(string(b), "\r\n", "\n"))
		if n := utf8.RuneCountInString(s); n == 0 || n > limit {
			return "", fmt.Errorf("%s/%s is %d characters; Play takes 1 to %d", d, name, n, limit)
		}
		return s, nil
	}
	t := Text{Language: lang}
	var e1, e2, e3 error
	t.Title, e1 = read("title.txt", 30)
	t.ShortDescription, e2 = read("short-description.txt", 80)
	t.FullDescription, e3 = read("full-description.txt", 4000)
	return t, errors.Join(e1, e2, e3)
}

// ImageSet is one kind of listing image, read and checked.
type ImageSet struct {
	Kind  string // Play's imageType
	Files []images.File
}

// ReadImages reads and checks every image of the listing.
func ReadImages(dir string) ([]ImageSet, error) {
	one := func(name, kind string, w, h int) (ImageSet, error) {
		f, err := images.Load(filepath.Join(dir, name))
		if err != nil {
			return ImageSet{}, err
		}
		if f.Width != w || f.Height != h {
			return ImageSet{}, fmt.Errorf("%s is %dx%d; Play wants %dx%d", f.Path, f.Width, f.Height, w, h)
		}
		return ImageSet{Kind: kind, Files: []images.File{f}}, nil
	}
	icon, err := one("icon-512.png", "icon", 512, 512)
	if err != nil {
		return nil, err
	}
	feature, err := one("feature-graphic.png", "featureGraphic", 1024, 500)
	if err != nil {
		return nil, err
	}
	sets := []ImageSet{icon, feature}
	for _, s := range []struct {
		dir, kind string
		min       int
	}{{"phone", "phoneScreenshots", 2}, {"tablet-7", "sevenInchScreenshots", 0}, {"tablet-10", "tenInchScreenshots", 0}} {
		files, err := images.Dir(filepath.Join(dir, s.dir))
		if err != nil {
			return nil, err
		}
		if len(files) == 0 && s.min == 0 {
			continue
		}
		if len(files) < max(s.min, 1) || len(files) > 8 {
			return nil, fmt.Errorf("%s/%s has %d screenshots; Play takes %d to 8", dir, s.dir, len(files), max(s.min, 1))
		}
		for _, f := range files {
			long, short := max(f.Width, f.Height), min(f.Width, f.Height)
			if short < 320 || long > 3840 || long > 2*short {
				return nil, fmt.Errorf("%s is %dx%d; Play takes 320 to 3840 px a side, the long side at most twice the short", f.Path, f.Width, f.Height)
			}
		}
		sets = append(sets, ImageSet{Kind: s.kind, Files: files})
	}
	return sets, nil
}

// Contact is the listing's public contact details; empty fields are left
// as they are.
type Contact struct{ Email, Website string }

// UpdateListing puts the texts, contact details and images on the edit.
// With dry, it reads and compares only, and changes nothing.
func (p *Client) UpdateListing(ctx context.Context, edit, dir, lang string, contact Contact, dry bool) error {
	t, err := ReadText(dir, lang)
	if err != nil {
		return err
	}
	sets, err := ReadImages(dir)
	if err != nil {
		return err
	}
	var details struct {
		DefaultLanguage string `json:"defaultLanguage"`
	}
	if err := p.Do(ctx, "GET", p.App()+"/edits/"+edit+"/details", nil, nil, 0, &details); err != nil {
		return err
	}
	if d := details.DefaultLanguage; d != "" && d != lang {
		p.l.Hint("Play's default language is %s, and this listing is %s: the %s listing stays as it is", d, lang, d)
	}
	if dry {
		p.l.Info("listing %s: %q, %d-character description (not sent: dry run)", lang, t.Title, utf8.RuneCountInString(t.FullDescription))
	} else {
		if err := p.Do(ctx, "PUT", p.App()+"/edits/"+edit+"/listings/"+lang, t, nil, 0, nil); err != nil {
			return err
		}
		p.l.OK("listing %s: %q, %d-character description", lang, t.Title, utf8.RuneCountInString(t.FullDescription))
	}
	if contact.Email != "" || contact.Website != "" {
		details := map[string]any{} // defaultLanguage left as it is
		if contact.Email != "" {
			details["contactEmail"] = contact.Email
		}
		if contact.Website != "" {
			details["contactWebsite"] = contact.Website
		}
		if !dry {
			if err := p.Do(ctx, "PATCH", p.App()+"/edits/"+edit+"/details", details, nil, 0, nil); err != nil {
				return err
			}
			p.l.OK("contact details set")
		}
	}
	for _, set := range sets {
		u := p.App() + "/edits/" + edit + "/listings/" + lang + "/" + set.Kind
		var have struct {
			Images []struct {
				Sha1   string `json:"sha1"`
				Sha256 string `json:"sha256"`
			} `json:"images"`
		}
		var pe *Error
		if err := p.Do(ctx, "GET", u, nil, nil, 0, &have); errors.As(err, &pe) && pe.Status == 404 {
			have.Images = nil // a language with no listing yet: no images either
		} else if err != nil {
			return err
		}
		same := len(have.Images) == len(set.Files)
		for i := 0; same && i < len(set.Files); i++ {
			s256 := sha256.Sum256(set.Files[i].Data)
			s1 := sha1.Sum(set.Files[i].Data)
			same = have.Images[i].Sha256 == hex.EncodeToString(s256[:]) || have.Images[i].Sha256 == "" && have.Images[i].Sha1 == hex.EncodeToString(s1[:])
		}
		switch {
		case same:
			p.l.Skip("%s: Play already has these %d image(s)", set.Kind, len(set.Files))
			continue
		case dry:
			p.l.Info("%s: %d on Play, %d here, not the same: would replace them", set.Kind, len(have.Images), len(set.Files))
			continue
		}
		if err := p.Do(ctx, "DELETE", u, nil, nil, 0, nil); err != nil {
			return err
		}
		for _, f := range set.Files {
			up := playUpload + p.pkg + "/edits/" + edit + "/listings/" + lang + "/" + set.Kind + "?uploadType=media"
			if err := p.do(ctx, "POST", up, nil, bytes.NewReader(f.Data), int64(len(f.Data)), "image/png", nil); err != nil {
				return fmt.Errorf("%s: %w", f.Path, err)
			}
		}
		p.l.OK("%s: %d image(s) uploaded", set.Kind, len(set.Files))
	}
	return nil
}
