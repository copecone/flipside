package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const (
	configFileName      = "config.json"
	originalPPDFileName = "original.ppd"
)

// PrinterConfig stores the backed-up metadata and duplex settings for a wrapped printer.
type PrinterConfig struct {
	Printer       string `json:"printer"`
	OriginalURI   string `json:"original_uri"`
	OriginalPPD   string `json:"original_ppd"`
	FinalMIME     string `json:"final_mime"`
	FilterMIME    string `json:"filter_mime,omitempty"`
	UsePPDFilters bool   `json:"use_ppd_filters,omitempty"`
	EvenOrder     string `json:"even_order"`
	LongRotate    int    `json:"long_rotate"`
	ShortRotate   int    `json:"short_rotate"`
	WrappedAt     string `json:"wrapped_at,omitempty"`
}

// Validate checks all fields of PrinterConfig.
func (c PrinterConfig) Validate() error {
	if err := ValidatePrinterName(c.Printer); err != nil {
		return err
	}
	if _, err := ExtractScheme(c.OriginalURI); err != nil {
		return fmt.Errorf("original_uri: %w", err)
	}
	if c.OriginalPPD == "" {
		return errors.New("original_ppd must not be empty")
	}
	if err := ValidateMIME(c.FinalMIME); err != nil {
		return fmt.Errorf("final_mime: %w", err)
	}
	if c.FilterMIME != "" {
		if err := ValidateMIME(c.FilterMIME); err != nil {
			return fmt.Errorf("filter_mime: %w", err)
		}
	}
	if err := ValidateEvenOrder(c.EvenOrder); err != nil {
		return err
	}
	if err := ValidateRotation(c.LongRotate); err != nil {
		return err
	}
	if err := ValidateRotation(c.ShortRotate); err != nil {
		return err
	}
	return nil
}

// EffectiveFilterMIME returns the MIME type to pass to cupsfilter -m when
// UsePPDFilters is false.
func (c PrinterConfig) EffectiveFilterMIME() string {
	if c.FilterMIME != "" {
		return c.FilterMIME
	}
	return c.FinalMIME
}

// Store manages per-printer metadata under BaseDir (default /etc/flipside).
type Store struct {
	BaseDir string
}

// NewStore creates a Store rooted at baseDir (defaults to DefaultConfigDir if empty).
func NewStore(baseDir string) *Store {
	if baseDir == "" {
		baseDir = DefaultConfigDir
	}
	return &Store{BaseDir: baseDir}
}

// PrinterDir returns /etc/flipside/<printer> after validating the printer name.
func (s *Store) PrinterDir(printer string) (string, error) {
	if err := ValidatePrinterName(printer); err != nil {
		return "", err
	}
	return filepath.Join(s.BaseDir, printer), nil
}

// ConfigPath returns /etc/flipside/<printer>/config.json.
func (s *Store) ConfigPath(printer string) (string, error) {
	dir, err := s.PrinterDir(printer)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, configFileName), nil
}

// OriginalPPDPath returns /etc/flipside/<printer>/original.ppd.
func (s *Store) OriginalPPDPath(printer string) (string, error) {
	dir, err := s.PrinterDir(printer)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, originalPPDFileName), nil
}

// Exists reports whether a saved config.json exists for printer.
func (s *Store) Exists(printer string) (bool, error) {
	p, err := s.ConfigPath(printer)
	if err != nil {
		return false, err
	}
	_, err = os.Stat(p)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

// Save atomically writes PrinterConfig to /etc/flipside/<printer>/config.json.
func (s *Store) Save(cfg PrinterConfig) error {
	if cfg.WrappedAt == "" {
		cfg.WrappedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	dir, err := s.PrinterDir(cfg.Printer)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create printer config dir: %w", err)
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	data = append(data, '\n')
	return writeFileAtomic(filepath.Join(dir, configFileName), data, 0o644)
}

// SaveOriginalPPD atomically writes the backed-up original PPD bytes.
func (s *Store) SaveOriginalPPD(printer string, data []byte) (string, error) {
	dir, err := s.PrinterDir(printer)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create printer config dir: %w", err)
	}
	dst := filepath.Join(dir, originalPPDFileName)
	if err := writeFileAtomic(dst, data, 0o644); err != nil {
		return "", err
	}
	return dst, nil
}

// ReadOriginalPPD reads the backed-up original PPD for printer.
func (s *Store) ReadOriginalPPD(printer string) ([]byte, error) {
	p, err := s.OriginalPPDPath(printer)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(p)
}

// Load reads and validates PrinterConfig for printer.
func (s *Store) Load(printer string) (PrinterConfig, error) {
	p, err := s.ConfigPath(printer)
	if err != nil {
		return PrinterConfig{}, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return PrinterConfig{}, fmt.Errorf("read printer config: %w", err)
	}
	var cfg PrinterConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return PrinterConfig{}, fmt.Errorf("parse printer config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return PrinterConfig{}, fmt.Errorf("invalid config for %q: %w", printer, err)
	}
	return cfg, nil
}

// Delete removes /etc/flipside/<printer>/ and its contents.
func (s *Store) Delete(printer string) error {
	dir, err := s.PrinterDir(printer)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("remove printer config dir: %w", err)
	}
	return nil
}

// List returns all valid wrapped printer configurations sorted by printer name.
func (s *Store) List() ([]PrinterConfig, error) {
	entries, err := os.ReadDir(s.BaseDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read config directory %s: %w", s.BaseDir, err)
	}

	var configs []PrinterConfig
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if err := ValidatePrinterName(name); err != nil {
			continue
		}
		exists, err := s.Exists(name)
		if err != nil || !exists {
			continue
		}
		cfg, err := s.Load(name)
		if err != nil {
			return nil, fmt.Errorf("load config for %q: %w", name, err)
		}
		configs = append(configs, cfg)
	}

	sort.Slice(configs, func(i, j int) bool {
		return configs[i].Printer < configs[j].Printer
	})
	return configs, nil
}

func writeFileAtomic(dst string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(dst)
	tmp, err := os.CreateTemp(dir, ".flipside-tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return fmt.Errorf("rename temp file to %s: %w", dst, err)
	}
	cleanup = false
	return nil
}
