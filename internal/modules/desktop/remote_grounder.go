package desktop

import (
	"bytes"
	"cmp"
	"context"
	"image"
	"image/jpeg"
	"image/png"
	"math"
	"strings"
	"time"
)

const maxRemoteGrounderJPEGBytes = 512 * 1024

type RemoteNodeGrounder struct {
	cfg       GroundingConfig
	transport NodeGrounderTransport
	ownerID   string
}

func NewRemoteNodeGrounder(cfg *GroundingConfig, transport NodeGrounderTransport, ownerID string) *RemoteNodeGrounder {
	var c GroundingConfig
	if cfg != nil {
		c = *cfg
	}
	return &RemoteNodeGrounder{
		cfg:       c,
		transport: transport,
		ownerID:   strings.TrimSpace(ownerID),
	}
}

func encodeMaskedFrameToBoundedJPEG(pngBytes []byte) ([]byte, error) {
	if len(pngBytes) == 0 {
		return nil, Errorf(ErrorCodeInvalidArgument, "masked frame bytes are required for remote grounding")
	}
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		return nil, Wrapf(ErrorCodeInvalidArgument, err, "decode masked frame PNG for remote grounding")
	}
	b := img.Bounds()
	work := img
	if b.Dx() > maxGrounderFrameWidth {
		nrgba, ok := img.(*image.NRGBA)
		if !ok {
			nrgba, _ = ApplyRedactionMask(img, nil)
		}
		work = downscaleNearest(nrgba, maxGrounderFrameWidth, 0)
	}
	for _, quality := range []int{82, 68, 52} {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, work, &jpeg.Options{Quality: quality}); err != nil {
			return nil, Wrapf(ErrorCodeBackendFailed, err, "encode masked JPEG for remote grounding")
		}
		if buf.Len() <= maxRemoteGrounderJPEGBytes {
			return buf.Bytes(), nil
		}
	}
	nrgba, ok := work.(*image.NRGBA)
	if !ok {
		nrgba, _ = ApplyRedactionMask(work, nil)
	}
	half := downscaleNearest(nrgba, max(work.Bounds().Dx()/2, 320), 0)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, half, &jpeg.Options{Quality: 55}); err != nil {
		return nil, Wrapf(ErrorCodeBackendFailed, err, "encode downscaled masked JPEG for remote grounding")
	}
	if buf.Len() > maxRemoteGrounderJPEGBytes {
		return nil, Errorf(ErrorCodeLocalGrounderUnavailable, "masked frame exceeds %d-byte remote grounder limit", maxRemoteGrounderJPEGBytes)
	}
	return buf.Bytes(), nil
}

func (g *RemoteNodeGrounder) Ground(ctx context.Context, req *GroundRequest) (GroundResult, error) {
	if g == nil || g.transport == nil || req == nil || req.MaskedFrame == nil {
		return GroundResult{}, Errorf(ErrorCodeLocalGrounderUnavailable, "remote node grounder is unavailable")
	}
	nodeID := strings.TrimSpace(g.cfg.GrounderNodeID)
	if nodeID == "" {
		return GroundResult{}, Errorf(ErrorCodeInvalidArgument, "grounder_node_id is required for split-compute grounding")
	}
	jpegBytes, err := encodeMaskedFrameToBoundedJPEG(req.MaskedFrame.PNGBytes)
	if err != nil {
		return GroundResult{}, err
	}
	timeout := time.Duration(g.cfg.Timeout)
	if timeout < MinGroundingTimeout || timeout > MaxGroundingTimeout {
		timeout = 4 * time.Second
	}
	ownerID := cmp.Or(strings.TrimSpace(req.OwnerID), strings.TrimSpace(g.ownerID))
	if ownerID == "" {
		return GroundResult{}, Errorf(ErrorCodePolicyDenied, "owner_id is required for remote node grounding")
	}
	res, err := g.transport.GroundOnNode(ctx, ownerID, nodeID, req.TargetDescription, jpegBytes, timeout)
	if err != nil {
		return GroundResult{}, err
	}
	if res.XNorm < 0 || res.XNorm > 1000 || res.YNorm < 0 || res.YNorm > 1000 {
		return GroundResult{}, Errorf(ErrorCodeGroundingLowConfidence, "remote grounder returned out-of-range coordinates (%d, %d)", res.XNorm, res.YNorm)
	}
	if math.IsNaN(res.Confidence) || math.IsInf(res.Confidence, 0) || res.Confidence < 0 || res.Confidence > 1 {
		return GroundResult{}, Errorf(ErrorCodeGroundingLowConfidence, "remote grounder returned invalid confidence")
	}
	if res.Provider == "" {
		res.Provider = "remote_node_grounder"
	}
	return ResolveAndVerifyGroundedPoint(req, &res)
}
