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

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func nextObjectPage(out *s3.ListObjectsV2Output, seen map[string]struct{}) (*string, error) {
	if !aws.ToBool(out.IsTruncated) {
		return nil, nil
	}
	token := aws.ToString(out.NextContinuationToken)
	if token == "" {
		return nil, errors.New("incomplete object listing: truncated response has no continuation token")
	}
	if _, ok := seen[token]; ok {
		return nil, errors.New("incomplete object listing: continuation token was repeated")
	}
	seen[token] = struct{}{}
	return out.NextContinuationToken, nil
}
