package alicloud

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

func policyNames(policies []*policyDetail) []string {
	names := make([]string, 0, len(policies))
	for _, policy := range policies {
		names = append(names, policy.PolicyName.ValueString())
	}
	return names
}

func assertStringSlicesEqual(t *testing.T, actual, expected []string) {
	t.Helper()
	if len(actual) != len(expected) {
		t.Fatalf("expected %v, got %v", expected, actual)
	}
	for i := range expected {
		if actual[i] != expected[i] {
			t.Fatalf("expected %v, got %v", expected, actual)
		}
	}
}

func TestIsCombinedPolicyName(t *testing.T) {
	testCases := []struct {
		userName   string
		policyName string
		expected   bool
	}{
		{"dq.zou", "dq.zou-1", true},
		{"dq.zou", "dq.zou-12", true},
		{"dq.zou", "dq.zou", false},
		{"dq.zou", "dq.zou-", false},
		{"dq.zou", "dq.zou-x", false},
		{"dq.zou", "dq.zou-1-2", false},
		{"dq.zou", "dq.zou1", false},
		{"dq.zou", "otheruser-1", false},
		{"dq.zou", "AliyunECSFullAccess", false},
		{"dq.zou-1", "dq.zou-1-1", true},
		{"dq.zou-1", "dq.zou-2", false},
	}

	for _, testCase := range testCases {
		if actual := isCombinedPolicyName(testCase.userName, testCase.policyName); actual != testCase.expected {
			t.Errorf("isCombinedPolicyName(%q, %q) = %v, expected %v",
				testCase.userName, testCase.policyName, actual, testCase.expected)
		}
	}
}

func TestMigrateLegacyExcludedPolicies(t *testing.T) {
	state := &ramPolicyResourceModel{
		UserName: types.StringValue("dq.zou"),
		CombinedPolicesDetail: []*policyDetail{
			{PolicyName: types.StringValue("dq.zou-1")},
			{PolicyName: types.StringValue("shared-ecs-policy")},
			{PolicyName: types.StringValue("dq.zou-2")},
			{PolicyName: types.StringValue("AliyunECSFullAccess")},
		},
	}

	migrateLegacyExcludedPolicies(state)

	assertStringSlicesEqual(t, policyNames(state.CombinedPolicesDetail), []string{"dq.zou-1", "dq.zou-2"})
	assertStringSlicesEqual(t, policyNames(state.ExcludedPolicesDetail), []string{"shared-ecs-policy", "AliyunECSFullAccess"})

	migrateLegacyExcludedPolicies(state)

	assertStringSlicesEqual(t, policyNames(state.CombinedPolicesDetail), []string{"dq.zou-1", "dq.zou-2"})
	assertStringSlicesEqual(t, policyNames(state.ExcludedPolicesDetail), []string{"shared-ecs-policy", "AliyunECSFullAccess"})

	emptyState := &ramPolicyResourceModel{UserName: types.StringValue("dq.zou")}
	migrateLegacyExcludedPolicies(emptyState)

	if len(emptyState.CombinedPolicesDetail) != 0 || len(emptyState.ExcludedPolicesDetail) != 0 {
		t.Errorf("expected empty lists for empty state, got combined %v and excluded %v",
			policyNames(emptyState.CombinedPolicesDetail), policyNames(emptyState.ExcludedPolicesDetail))
	}
}
