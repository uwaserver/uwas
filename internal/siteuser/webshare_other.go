//go:build !unix

package siteuser

func keepWebWritable(string) error { return nil }
