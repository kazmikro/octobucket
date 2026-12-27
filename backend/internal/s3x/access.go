package s3x

import (
	"context"
	"crypto/md5" //nolint:gosec // the SSE-C protocol identifies keys by MD5
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

// ObjectRef addresses an object; an empty VersionID means the current version.
type ObjectRef struct {
	Bucket    string
	Key       string
	VersionID string
}

const CustomerKeySize = source.CustomerKeySize

const customerKeyAlgorithm = "AES256"

type CustomerKey = source.CustomerKey

func NewCustomerKey(raw []byte) (CustomerKey, error) { return source.NewCustomerKey(raw) }

// DetailWriteUnconfirmed: a write with a customer key was accepted, but the
// object found at the destination afterwards is not proven to be it.
const DetailWriteUnconfirmed = "writeUnconfirmed"

// Access is what reading or writing the content of an object takes besides
// its address. The zero value uses no customer key.
type Access struct {
	Key *CustomerKey
	// quirks tell how the provider answers for what was written (nil: as S3).
	quirks s3kind.Quirks
}

// sseHeaders are the three SSE-C request fields (all nil without a key).
type sseHeaders struct {
	algorithm *string
	key       *string
	keyMD5    *string
}

func (a Access) headers() sseHeaders {
	if a.Key == nil {
		return sseHeaders{}
	}
	raw := a.Key.Bytes()
	sum := md5.Sum(raw) //nolint:gosec // see the import
	return sseHeaders{
		algorithm: aws.String(customerKeyAlgorithm),
		key:       aws.String(base64.StdEncoding.EncodeToString(raw)),
		keyMD5:    aws.String(base64.StdEncoding.EncodeToString(sum[:])),
	}
}

func customerKeysOverTLS(endpoint string) bool {
	if endpoint == "" {
		return true // SDK-resolved service endpoints use HTTPS.
	}
	u, err := url.Parse(endpoint)
	return err == nil && u.Scheme == "https" && u.Host != ""
}

func hasCustomerKey(req *http.Request) bool {
	return req.Header.Get("X-Amz-Server-Side-Encryption-Customer-Key") != "" ||
		req.Header.Get("X-Amz-Copy-Source-Server-Side-Encryption-Customer-Key") != ""
}

type customerKeyTransport struct {
	next http.RoundTripper
}

func (t customerKeyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if hasCustomerKey(r) && r.URL.Scheme != "https" {
		if r.Body != nil {
			_ = r.Body.Close()
		}
		return nil, rpc.InvalidParamsf("customer-provided encryption keys require HTTPS")
	}
	return t.next.RoundTrip(r)
}

// confirmWrite checks that the object at ref is the one the write answered
// with etag (and ref's version) and that it is encrypted with the customer
// key. The ETags are compared here, not by the server with If-Match: a HEAD
// may answer an ETag of another form than the write (Quirks.IsWrittenETag).
// The data has already been published: a failed check must never trigger a
// second write or removal of the source of a move.
//
// size is the number of bytes written (-1 when unknown). Where the provider
// keeps zero-byte objects without the key (Quirks.StoresEmptyWithoutCustomerKey),
// a write of 0 bytes the key cannot read is confirmed by a HEAD without a key
// that must show the written object, unencrypted and empty; withoutKey then
// reports that it is stored plain.
func (a Access) confirmWrite(
	ctx context.Context, c *s3.Client, ref ObjectRef, etag string, size int64,
) (withoutKey bool, err error) {
	if a.Key == nil {
		return false, nil
	}
	q := a.quirks
	if q == nil {
		q = s3kind.Default{}
	}
	if !q.AddressesWrittenVersions() {
		ref.VersionID = ""
	}
	if etag == "" && (ref.VersionID == "" || ref.VersionID == "null") {
		return false, unconfirmedWrite("the storage answered without a version or ETag")
	}
	in := headInput(ref)
	a.applyHead(in)
	out, err := c.HeadObject(ctx, in)
	if err != nil {
		if size == 0 && q.StoresEmptyWithoutCustomerKey() && httpStatus(err) == http.StatusBadRequest {
			return true, confirmPlainEmpty(ctx, c, q, ref, etag)
		}
		return false, unconfirmedWrite(MapError(err).Error())
	}
	if !isWritten(q, out, ref, etag) {
		return false, unconfirmedWrite("another object is there now")
	}
	if aws.ToString(out.SSECustomerAlgorithm) != customerKeyAlgorithm ||
		aws.ToString(out.SSECustomerKeyMD5) != aws.ToString(in.SSECustomerKeyMD5) {
		return false, unconfirmedWrite("the storage did not confirm the requested customer key")
	}
	return false, nil
}

func confirmPlainEmpty(ctx context.Context, c *s3.Client, q s3kind.Quirks, ref ObjectRef, etag string) error {
	out, err := c.HeadObject(ctx, headInput(ref))
	if err != nil {
		return unconfirmedWrite(MapError(err).Error())
	}
	if !isWritten(q, out, ref, etag) {
		return unconfirmedWrite("another object is there now")
	}
	if out.ContentLength == nil || *out.ContentLength != 0 || aws.ToString(out.SSECustomerAlgorithm) != "" {
		return unconfirmedWrite("the storage did not confirm the requested customer key")
	}
	return nil
}

func isWritten(q s3kind.Quirks, out *s3.HeadObjectOutput, ref ObjectRef, etag string) bool {
	return (etag == "" || q.IsWrittenETag(strings.Trim(aws.ToString(out.ETag), `"`), etag)) &&
		(ref.VersionID == "" || aws.ToString(out.VersionId) == ref.VersionID)
}

func unconfirmedWrite(why string) error {
	return withDetail(rpc.Errorf(rpc.KindProtocol,
		"the destination accepted the write, but it could not be confirmed that the object there is "+
			"the one written with the customer key (%s); the object may exist", why), DetailWriteUnconfirmed)
}

// ApplyGet makes a download decrypt with the customer key.
func (a Access) ApplyGet(in *s3.GetObjectInput) {
	h := a.headers()
	in.SSECustomerAlgorithm, in.SSECustomerKey, in.SSECustomerKeyMD5 = h.algorithm, h.key, h.keyMD5
}

// ApplyPut makes an upload encrypt with the customer key.
func (a Access) ApplyPut(in *s3.PutObjectInput) {
	h := a.headers()
	in.SSECustomerAlgorithm, in.SSECustomerKey, in.SSECustomerKeyMD5 = h.algorithm, h.key, h.keyMD5
}

func (a Access) applyHead(in *s3.HeadObjectInput) {
	h := a.headers()
	in.SSECustomerAlgorithm, in.SSECustomerKey, in.SSECustomerKeyMD5 = h.algorithm, h.key, h.keyMD5
}

// applyCopy reads the source of a copy with src and encrypts the copy with dst.
func applyCopy(in *s3.CopyObjectInput, src, dst Access) {
	d, s := dst.headers(), src.headers()
	in.SSECustomerAlgorithm, in.SSECustomerKey, in.SSECustomerKeyMD5 = d.algorithm, d.key, d.keyMD5
	in.CopySourceSSECustomerAlgorithm = s.algorithm
	in.CopySourceSSECustomerKey = s.key
	in.CopySourceSSECustomerKeyMD5 = s.keyMD5
}

func (a Access) applyCreateMultipart(in *s3.CreateMultipartUploadInput) {
	h := a.headers()
	in.SSECustomerAlgorithm, in.SSECustomerKey, in.SSECustomerKeyMD5 = h.algorithm, h.key, h.keyMD5
}

func applyPartCopy(in *s3.UploadPartCopyInput, src, dst Access) {
	d, s := dst.headers(), src.headers()
	in.SSECustomerAlgorithm, in.SSECustomerKey, in.SSECustomerKeyMD5 = d.algorithm, d.key, d.keyMD5
	in.CopySourceSSECustomerAlgorithm = s.algorithm
	in.CopySourceSSECustomerKey = s.key
	in.CopySourceSSECustomerKeyMD5 = s.keyMD5
}

// headError classifies a failed HEAD. A HEAD response has no body, so a
// refusal over the encryption key is told apart only by its status: 400
// without a key means the object needs one; with a key, asking again
// without it shows whether the key or the permissions were the problem.
func headError(ctx context.Context, c *s3.Client, ref ObjectRef, a Access, err error) error {
	status := httpStatus(err)
	if a.Key == nil {
		if status == 400 {
			return withDetail(rpc.Errorf(rpc.KindKeyRequired,
				"the object is encrypted with a customer key (SSE-C); its key is needed"),
				"sseC")
		}
		return MapError(err)
	}
	if status != 400 && status != 403 {
		return MapError(err)
	}
	in := headInput(ref)
	_, plainErr := c.HeadObject(ctx, in)
	switch {
	case plainErr == nil:
		return rpc.Errorf(rpc.KindKeyMismatch,
			"the object is not encrypted with a customer key (SSE-C)")
	case httpStatus(plainErr) == 400:
		return rpc.Errorf(rpc.KindKeyMismatch,
			"the encryption key does not match the object")
	}
	return MapError(err)
}

func headInput(ref ObjectRef) *s3.HeadObjectInput {
	in := &s3.HeadObjectInput{Bucket: aws.String(ref.Bucket), Key: aws.String(ref.Key)}
	if ref.VersionID != "" {
		in.VersionId = aws.String(ref.VersionID)
	}
	return in
}

func httpStatus(err error) int {
	var re *awshttp.ResponseError
	if errors.As(err, &re) {
		return re.HTTPStatusCode()
	}
	return 0
}
