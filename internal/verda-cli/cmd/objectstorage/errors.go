// Copyright 2026 Verda Cloud Oy
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package objectstorage

import (
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/aws/smithy-go"

	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
)

// translateError normalises AWS SDK errors into cmdutil.AgentError values so
// the project-wide error classifier can present them consistently.
func translateError(err error) error {
	if err == nil {
		return nil
	}

	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.ErrorCode() {
		case "NoSuchBucket":
			return cmdutil.NewNotFoundError("bucket", apiErr.ErrorMessage())
		case "NoSuchKey":
			return cmdutil.NewNotFoundError("object", apiErr.ErrorMessage())
		case "AccessDenied", "InvalidAccessKeyId", "SignatureDoesNotMatch":
			return cmdutil.NewAuthError(apiErr.ErrorMessage())
		case "BucketAlreadyOwnedByYou", "BucketAlreadyExists":
			return cmdutil.NewValidationError("bucket", apiErr.ErrorMessage())
		case "BucketNotEmpty":
			return cmdutil.NewValidationError("bucket", "bucket is not empty — pass --force to delete its contents first")
		case "NoSuchUpload":
			return cmdutil.NewNotFoundError("upload", apiErr.ErrorMessage())
		}
	}

	if isNetworkError(err) {
		return cmdutil.NewAPIError("cannot reach Verda S3 endpoint: "+err.Error(), 0)
	}

	return err
}

// bucketCreateBlockedMsg: the S3 gateway refuses CreateBucket with 403 by design (CC-714);
// drop this mapping once S3 bucket creation is allowed.
const bucketCreateBlockedMsg = "bucket creation over S3 is not supported (403 FORBIDDEN): create the bucket " +
	"in the Verda console or with the cloud API (POST /v1/object-storage/buckets), then use it with verda object-storage"

// translateCreateBucketError explains a plain 403 from CreateBucket. 403s with a specific
// code (bad key, clock skew, expired token, ...) and everything else go through translateError.
func translateCreateBucketError(err error) error {
	var resp interface{ HTTPStatusCode() int }
	if !errors.As(err, &resp) || resp.HTTPStatusCode() != http.StatusForbidden {
		return translateError(err)
	}
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.ErrorCode() {
		case "", "AccessDenied", "Forbidden":
		default:
			return translateError(err)
		}
	}
	return cmdutil.NewAPIError(bucketCreateBlockedMsg, http.StatusForbidden)
}

// isNoSuchUpload reports whether err is the S3/RGW NoSuchUpload (404) returned
// when a multipart UploadId is unknown — expired, aborted, or never existed.
// The resume decision tree treats this as "drop checkpoint + fresh upload".
// Keeps smithy imports isolated to this file.
func isNoSuchUpload(err error) bool {
	if err == nil {
		return false
	}
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		return apiErr.ErrorCode() == "NoSuchUpload"
	}
	return false
}

func isNetworkError(err error) bool {
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such host") ||
		strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "i/o timeout")
}
