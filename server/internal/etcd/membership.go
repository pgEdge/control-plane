package etcd

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"

	"go.etcd.io/etcd/api/v3/etcdserverpb"
	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/pgEdge/control-plane/server/internal/certificates"
	"github.com/pgEdge/control-plane/server/internal/ds"
)

var (
	ErrMinimumClusterSize = errors.New("cannot remove a member from a cluster with less than three nodes")
	ErrCannotRemoveSelf   = errors.New("cannot remove self from cluster")
	ErrInvalidJoinToken   = errors.New("invalid join token")
)

func RemoveHost(
	ctx context.Context,
	client *clientv3.Client,
	certSvc *certificates.Service,
	hostID string,
) error {
	if err := RemoveMember(ctx, client, hostID); err != nil {
		return err
	}

	return RemoveHostCredentials(ctx, client, certSvc, hostID)
}

func RemoveMember(ctx context.Context, client *clientv3.Client, hostID string) error {
	resp, err := client.MemberList(ctx)
	if err != nil {
		return fmt.Errorf("failed to list members: %w", err)
	}
	member := findMember(resp.Members, hostID)
	if member == nil {
		return nil
	}
	if len(resp.Members) < 3 {
		return ErrMinimumClusterSize
	}
	_, err = client.MemberRemove(ctx, member.ID)
	if err != nil {
		return fmt.Errorf("failed to remove member: %w", err)
	}

	return nil
}

// JoinToken returns the current join token. A CA rotation replaces the join
// token, and this server may not have reloaded its CAs since the last one
// completed, so it reloads them first.
func JoinToken(ctx context.Context, certSvc *certificates.Service) (string, error) {
	if err := certSvc.Reload(ctx); err != nil {
		return "", fmt.Errorf("failed to reload CAs: %w", err)
	}
	return certSvc.JoinToken(), nil
}

// VerifyJoinToken checks the given token against the current join token. It
// reloads the CAs first, so that a token that a completed rotation has
// replaced is never accepted.
func VerifyJoinToken(ctx context.Context, certSvc *certificates.Service, in string) error {
	token, err := JoinToken(ctx, certSvc)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(in), []byte(token)) != 1 {
		return ErrInvalidJoinToken
	}
	return nil
}

func GetClusterLeader(ctx context.Context, client *clientv3.Client) (*ClusterMember, error) {
	leader, err := getLeaderMember(ctx, client)
	if err != nil {
		return nil, err
	}

	return &ClusterMember{
		Name:       leader.Name,
		PeerURLs:   leader.PeerURLs,
		ClientURLs: leader.ClientURLs,
	}, nil
}

func findMember(members []*etcdserverpb.Member, memberName string) *etcdserverpb.Member {
	for _, m := range members {
		if m.Name == memberName {
			return m
		}
	}
	return nil
}

func getLeaderMember(ctx context.Context, client *clientv3.Client) (*etcdserverpb.Member, error) {
	endpoints := client.Endpoints()
	if len(endpoints) == 0 {
		return nil, errors.New("client has no endpoints")
	}

	status, err := client.Status(ctx, endpoints[0])
	if err != nil {
		return nil, fmt.Errorf("failed to get initial endpoint status: %w", err)
	}

	members, err := client.MemberList(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list cluster members: %w", err)
	}

	for _, member := range members.Members {
		if member.ID == status.Leader {
			return member, nil
		}
	}

	return nil, errors.New("cluster has no leader")
}

func UpdateMemberPeerURLs(ctx context.Context, client *clientv3.Client, memberName string, newPeerURLs []string) (bool, error) {
	resp, err := client.MemberList(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to list members: %w", err)
	}

	member := findMember(resp.Members, memberName)
	if member == nil {
		return false, fmt.Errorf("member %s not found", memberName)
	}

	if ds.SetSymmetricDifference(member.PeerURLs, newPeerURLs).Size() == 0 {
		return false, nil // No change needed
	}

	_, err = client.MemberUpdate(ctx, member.ID, newPeerURLs)
	if err != nil {
		return false, fmt.Errorf("failed to update member peer URLs: %w", err)
	}

	return true, nil
}
