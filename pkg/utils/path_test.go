package utils

import (
	"reflect"
	"testing"
)

func TestEncodePath(t *testing.T) {
	t.Log(EncodePath("http://localhost:5244/d/123#.png"))
}

func TestFixAndCleanPath(t *testing.T) {
	datas := map[string]string{
		"":                          "/",
		".././":                     "/",
		"../../.../":                "/...",
		"x//\\y/":                   "/x/y",
		".././.x/.y/.//..x../..y..": "/.x/.y/..x../..y..",
	}
	for key, value := range datas {
		if FixAndCleanPath(key) != value {
			t.Logf("raw %s fix fail", key)
		}
	}
}

func TestGetPathHierarchy(t *testing.T) {
	testCases := map[string][]string{
		"":                                    {"/"},
		"/":                                   {"/"},
		"/home":                               {"/", "/home"},
		"/home/user":                          {"/", "/home", "/home/user"},
		"/home/user/documents":                {"/", "/home", "/home/user", "/home/user/documents"},
		"/home/user/documents/files/test.txt": {"/", "/home", "/home/user", "/home/user/documents", "/home/user/documents/files", "/home/user/documents/files/test.txt"},
		"home":                                {"/", "/home"},
		"home/user":                           {"/", "/home", "/home/user"},
		"./home/":                             {"/", "/home"},
		"..//home//user/../././":              {"/", "/home"},
		"/home///user///documents///":         {"/", "/home", "/home/user", "/home/user/documents"},
		"/home/user with spaces/doc":          {"/", "/home", "/home/user with spaces", "/home/user with spaces/doc"},
		"/home/user@domain.com/files":         {"/", "/home", "/home/user@domain.com", "/home/user@domain.com/files"},
		"/home/.hidden/.config":               {"/", "/home", "/home/.hidden", "/home/.hidden/.config"},
	}

	for input, expected := range testCases {
		t.Run(input, func(t *testing.T) {
			result := GetPathHierarchy(input)
			if !reflect.DeepEqual(result, expected) {
				t.Errorf("GetPathHierarchy(%q) = %v, want %v", input, result, expected)
			}
		})
	}
}

func TestSplitSharePath(t *testing.T) {
	for _, tc := range []struct {
		input, output string
		share         bool
	}{
		{"/@s", "", true}, {"/@s/", "/", true}, {"/@s/id/f.txt", "/id/f.txt", true},
		{"/@S/id", "/id", true}, {"/@search-notes/f.txt", "/@search-notes/f.txt", false},
		{"/root/@s/id", "/root/@s/id", false}, {"/@s#notes", "/@s#notes", false},
	} {
		if path, share := SplitSharePath(tc.input); path != tc.output || share != tc.share {
			t.Errorf("SplitSharePath(%q) = %q, %v", tc.input, path, share)
		}
	}
}
