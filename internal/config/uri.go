package config

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// DeviceURI holds the parsed components of a flipside:// CUPS Device URI.
type DeviceURI struct {
	Printer        string
	EvenOrder      string
	LongRotate     int
	ShortRotate    int
	HasEvenOrder   bool
	HasLongRotate  bool
	HasShortRotate bool
}

// FormatDeviceURI constructs a canonical flipside:// Device URI for a wrapped printer.
func FormatDeviceURI(printer, evenOrder string, longRotate, shortRotate int) (string, error) {
	if err := ValidatePrinterName(printer); err != nil {
		return "", err
	}
	if err := ValidateEvenOrder(evenOrder); err != nil {
		return "", err
	}
	if err := ValidateRotation(longRotate); err != nil {
		return "", err
	}
	if err := ValidateRotation(shortRotate); err != nil {
		return "", err
	}

	q := url.Values{}
	q.Set("even_order", evenOrder)
	q.Set("long_rotate", strconv.Itoa(longRotate))
	q.Set("short_rotate", strconv.Itoa(shortRotate))

	u := &url.URL{
		Scheme:   Scheme,
		Host:     printer,
		RawQuery: q.Encode(),
	}
	return u.String(), nil
}

// ParseDeviceURI parses and validates a flipside://<printer>?... Device URI.
func ParseDeviceURI(raw string) (DeviceURI, error) {
	if strings.TrimSpace(raw) == "" {
		return DeviceURI{}, fmt.Errorf("empty device URI")
	}

	u, err := url.Parse(raw)
	if err != nil {
		return DeviceURI{}, fmt.Errorf("invalid device URI: %w", err)
	}
	if !strings.EqualFold(u.Scheme, Scheme) {
		return DeviceURI{}, fmt.Errorf("unexpected URI scheme %q: expected %q", u.Scheme, Scheme)
	}
	if u.User != nil {
		return DeviceURI{}, fmt.Errorf("device URI must not contain userinfo")
	}
	if u.Port() != "" {
		return DeviceURI{}, fmt.Errorf("device URI must not contain a port")
	}
	if u.Path != "" && u.Path != "/" {
		return DeviceURI{}, fmt.Errorf("device URI must not contain a path: %q", u.Path)
	}

	printer := u.Host
	if err := ValidatePrinterName(printer); err != nil {
		return DeviceURI{}, err
	}

	res := DeviceURI{
		Printer:     printer,
		EvenOrder:   EvenOrderReverse,
		LongRotate:  0,
		ShortRotate: 180,
	}

	q := u.Query()
	if v := q.Get("even_order"); v != "" {
		if err := ValidateEvenOrder(v); err != nil {
			return DeviceURI{}, err
		}
		res.EvenOrder = v
		res.HasEvenOrder = true
	}
	if v := q.Get("long_rotate"); v != "" {
		deg, err := strconv.Atoi(v)
		if err != nil {
			return DeviceURI{}, fmt.Errorf("invalid long_rotate %q: %w", v, err)
		}
		if err := ValidateRotation(deg); err != nil {
			return DeviceURI{}, err
		}
		res.LongRotate = deg
		res.HasLongRotate = true
	}
	if v := q.Get("short_rotate"); v != "" {
		deg, err := strconv.Atoi(v)
		if err != nil {
			return DeviceURI{}, fmt.Errorf("invalid short_rotate %q: %w", v, err)
		}
		if err := ValidateRotation(deg); err != nil {
			return DeviceURI{}, err
		}
		res.ShortRotate = deg
		res.HasShortRotate = true
	}

	return res, nil
}
