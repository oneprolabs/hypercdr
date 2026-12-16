package kube

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/minio/minio-go/v7"
)

func TestBucketLookupFromConfig(t *testing.T) {
	tests := []struct {
		name   string
		config map[string]string
		want   minio.BucketLookupType
	}{
		{name: "unset uses auto", config: map[string]string{}, want: minio.BucketLookupAuto},
		{name: "path style true", config: map[string]string{"s3ForcePathStyle": "true"}, want: minio.BucketLookupPath},
		{name: "virtual host false", config: map[string]string{"s3ForcePathStyle": "false"}, want: minio.BucketLookupDNS},
		{name: "invalid uses auto", config: map[string]string{"s3ForcePathStyle": "invalid"}, want: minio.BucketLookupAuto},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := bucketLookupFromConfig(tt.config); got != tt.want {
				t.Fatalf("bucket lookup = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestDeleteObjectPrefixResetsRetriesOnlyOnProgress(t *testing.T) {
	for _, canDelete := range []bool{true, false} {
		t.Run(fmt.Sprintf("makes progress: %t", canDelete), func(t *testing.T) {
			keys := map[string]bool{"scope/1": true, "scope/2": true, "scope/3": true, "scope/4": true, "scope/5": true}
			attempts := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/xml")
				if r.Method == http.MethodGet {
					fmt.Fprint(w, "<ListBucketResult><IsTruncated>false</IsTruncated>")
					for key := range keys {
						fmt.Fprintf(w, "<Contents><Key>%s</Key><Size>1</Size></Contents>", key)
					}
					fmt.Fprint(w, "</ListBucketResult>")
					return
				}
				attempts++
				var request struct {
					Objects []struct{ Key string } `xml:"Object"`
				}
				if err := xml.NewDecoder(r.Body).Decode(&request); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				fmt.Fprint(w, "<DeleteResult>")
				for index, object := range request.Objects {
					if canDelete && index == 0 {
						delete(keys, object.Key)
						fmt.Fprintf(w, "<Deleted><Key>%s</Key></Deleted>", object.Key)
					} else {
						fmt.Fprintf(w, "<Error><Key>%s</Key><Code>InternalError</Code><Message>retry</Message></Error>", object.Key)
					}
				}
				fmt.Fprint(w, "</DeleteResult>")
			}))
			defer server.Close()
			client, err := minio.New(strings.TrimPrefix(server.URL, "http://"), &minio.Options{Region: "us-east-1", BucketLookup: minio.BucketLookupPath})
			if err != nil {
				t.Fatal(err)
			}
			var progress int64
			ctx := WithObjectCleanupProgress(context.Background(), func(_ string, count int64) { progress = count })
			removed, err := deleteObjectPrefix(ctx, client, "test-bucket", "scope/")
			if canDelete && (err != nil || removed != 5 || progress != 5 || attempts != 5) {
				t.Fatalf("expected five successful partial deletions: removed=%d progress=%d attempts=%d error=%v", removed, progress, attempts, err)
			}
			if !canDelete && (err == nil || removed != 0 || progress != 0 || attempts != 3) {
				t.Fatalf("expected failure after three attempts with no progress: removed=%d progress=%d attempts=%d error=%v", removed, progress, attempts, err)
			}
		})
	}
}
