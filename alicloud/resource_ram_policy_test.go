package alicloud

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	alicloudRamClient "github.com/alibabacloud-go/ram-20150501/v2/client"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// testRamPolicySchema returns the resource schema for building plan and
// state values in tests.
func testRamPolicySchema(t *testing.T) schema.Schema {
	t.Helper()
	schemaResp := &resource.SchemaResponse{}
	(&ramPolicyResource{}).Schema(context.Background(), resource.SchemaRequest{}, schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("failed to build the resource schema: %v", schemaResp.Diagnostics)
	}
	return schemaResp.Schema
}

// testRamPolicyType returns the tftypes object type of the resource schema.
func testRamPolicyType(t *testing.T) tftypes.Type {
	t.Helper()
	return testRamPolicySchema(t).Type().TerraformType(context.Background())
}

// testRamPolicyValue builds a resource object value with the given
// attached_policies value, all the other attributes are null.
func testRamPolicyValue(t *testing.T, attachedPolicies tftypes.Value) tftypes.Value {
	t.Helper()
	policyDetailList := tftypes.List{ElementType: tftypes.Object{AttributeTypes: map[string]tftypes.Type{
		"policy_name":     tftypes.String,
		"policy_document": tftypes.String,
	}}}
	return tftypes.NewValue(testRamPolicyType(t), map[string]tftypes.Value{
		"user_name":                tftypes.NewValue(tftypes.String, "alice"),
		"attached_policies":        attachedPolicies,
		"attached_policies_detail": tftypes.NewValue(policyDetailList, nil),
		"combined_policies_detail": tftypes.NewValue(policyDetailList, nil),
		"excluded_policies_detail": tftypes.NewValue(policyDetailList, nil),
		"policies":                 tftypes.NewValue(policyDetailList, nil),
	})
}

// testPolicyListValue builds a known attached_policies list value from names.
func testPolicyListValue(names ...string) tftypes.Value {
	elements := make([]tftypes.Value, 0, len(names))
	for _, name := range names {
		elements = append(elements, tftypes.NewValue(tftypes.String, name))
	}
	return tftypes.NewValue(tftypes.List{ElementType: tftypes.String}, elements)
}

// testNullPolicyListValue builds a null attached_policies list value, e.g.
// after Read() nulled it because a policy went missing on AliCloud.
func testNullPolicyListValue() tftypes.Value {
	return tftypes.NewValue(tftypes.List{ElementType: tftypes.String}, nil)
}

// testUnknownPolicyListValue builds an attached_policies list value with one
// known and one unknown element, e.g. a reference to a resource that is
// created in the same apply.
func testUnknownPolicyListValue(name string) tftypes.Value {
	return tftypes.NewValue(tftypes.List{ElementType: tftypes.String}, []tftypes.Value{
		tftypes.NewValue(tftypes.String, name),
		tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
	})
}

// testRunModifyPlan runs ModifyPlan with the given plan and state values, a
// nil state means the resource does not exist yet (create).
func testRunModifyPlan(t *testing.T, r *ramPolicyResource, plan tftypes.Value, state *tftypes.Value) *resource.ModifyPlanResponse {
	t.Helper()
	resourceSchema := testRamPolicySchema(t)
	req := resource.ModifyPlanRequest{
		Plan: tfsdk.Plan{Raw: plan, Schema: resourceSchema},
	}
	if state == nil {
		req.State = tfsdk.State{Raw: tftypes.NewValue(testRamPolicyType(t), nil), Schema: resourceSchema}
	} else {
		req.State = tfsdk.State{Raw: *state, Schema: resourceSchema}
	}
	resp := &resource.ModifyPlanResponse{}
	r.ModifyPlan(context.Background(), req, resp)
	return resp
}

// testSeedPolicyExistence seeds the plan-time policy existence cache so the
// tests do not call the AliCloud API, policies that are not seeded would
// make policyExists call the zero-value client and fail loudly.
func testSeedPolicyExistence(client *alicloudRamClient.Client, policies map[string]bool) {
	cache, _ := policyExistenceCaches.LoadOrStore(client, &policyExistenceCache{})
	for name, exists := range policies {
		cache.(*policyExistenceCache).set(name, exists)
	}
}

// testTypesList builds a known types.List of strings from elements.
func testTypesList(t *testing.T, elements ...attr.Value) types.List {
	t.Helper()
	policies, diags := types.ListValue(types.StringType, elements)
	if diags.HasError() {
		t.Fatalf("failed to build the policies list: %v", diags)
	}
	return policies
}

func TestModifyPlanSkipsValidationWithoutNewPolicies(t *testing.T) {
	// Nothing is seeded in the existence cache, so if ModifyPlan attempted
	// to validate the policies it would call the zero-value client.
	r := &ramPolicyResource{client: &alicloudRamClient.Client{}}

	testCases := []struct {
		name  string
		plan  []string
		state []string
	}{
		{"unchanged", []string{"P1", "P2"}, []string{"P1", "P2"}},
		{"removed only", []string{"P1"}, []string{"P1", "P2"}},
		{"reordered", []string{"P2", "P1"}, []string{"P1", "P2"}},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			state := testRamPolicyValue(t, testPolicyListValue(testCase.state...))
			resp := testRunModifyPlan(t, r, testRamPolicyValue(t, testPolicyListValue(testCase.plan...)), &state)
			if len(resp.Diagnostics) != 0 {
				t.Fatalf("expected no diagnostics, got: %v", resp.Diagnostics)
			}
		})
	}
}

func TestModifyPlanValidatesOnlyNewPolicies(t *testing.T) {
	// P2 is newly added and does not exist on AliCloud, P1 is already in
	// state and must not be validated: it is not seeded, so validating it
	// would call the zero-value client.
	client := &alicloudRamClient.Client{}
	testSeedPolicyExistence(client, map[string]bool{"P2": false})
	r := &ramPolicyResource{client: client}

	state := testRamPolicyValue(t, testPolicyListValue("P1"))
	resp := testRunModifyPlan(t, r, testRamPolicyValue(t, testPolicyListValue("P1", "P2")), &state)

	if !resp.Diagnostics.HasError() {
		t.Fatalf("expected an error diagnostic, got: %v", resp.Diagnostics)
	}
	if len(resp.Diagnostics) != 1 {
		t.Fatalf("expected exactly one diagnostic, got: %v", resp.Diagnostics)
	}
	if summary := resp.Diagnostics[0].Summary(); summary != "[PLAN ERROR] Attached Policies Not Found" {
		t.Fatalf("unexpected diagnostic summary: %s", summary)
	}
	detail := resp.Diagnostics[0].Detail()
	if !strings.Contains(detail, "P2") {
		t.Fatalf("expected the diagnostic to mention P2, got: %s", detail)
	}
	if strings.Contains(detail, "P1") {
		t.Fatalf("expected the diagnostic to not mention P1, got: %s", detail)
	}
}

func TestModifyPlanPassesWhenNewPoliciesExist(t *testing.T) {
	client := &alicloudRamClient.Client{}
	testSeedPolicyExistence(client, map[string]bool{"P2": true})
	r := &ramPolicyResource{client: client}

	state := testRamPolicyValue(t, testPolicyListValue("P1"))
	resp := testRunModifyPlan(t, r, testRamPolicyValue(t, testPolicyListValue("P1", "P2")), &state)

	if len(resp.Diagnostics) != 0 {
		t.Fatalf("expected no diagnostics, got: %v", resp.Diagnostics)
	}
}

func TestModifyPlanValidatesAllPoliciesOnCreate(t *testing.T) {
	client := &alicloudRamClient.Client{}
	testSeedPolicyExistence(client, map[string]bool{"P1": true, "P2": false})
	r := &ramPolicyResource{client: client}

	resp := testRunModifyPlan(t, r, testRamPolicyValue(t, testPolicyListValue("P1", "P2")), nil)

	if !resp.Diagnostics.HasError() {
		t.Fatalf("expected an error diagnostic, got: %v", resp.Diagnostics)
	}
	detail := resp.Diagnostics[0].Detail()
	if !strings.Contains(detail, "P2") || strings.Contains(detail, "P1") {
		t.Fatalf("expected the diagnostic to only mention P2, got: %s", detail)
	}
}

func TestModifyPlanValidatesAllPoliciesAfterDriftNull(t *testing.T) {
	// Read() nulls attached_policies in state when a policy goes missing
	// on AliCloud, all the plan policies are then treated as new and
	// validated.
	client := &alicloudRamClient.Client{}
	testSeedPolicyExistence(client, map[string]bool{"P1": false, "P2": true})
	r := &ramPolicyResource{client: client}

	state := testRamPolicyValue(t, testNullPolicyListValue())
	resp := testRunModifyPlan(t, r, testRamPolicyValue(t, testPolicyListValue("P1", "P2")), &state)

	if !resp.Diagnostics.HasError() {
		t.Fatalf("expected an error diagnostic, got: %v", resp.Diagnostics)
	}
	if detail := resp.Diagnostics[0].Detail(); !strings.Contains(detail, "P1") {
		t.Fatalf("expected the diagnostic to mention P1, got: %s", detail)
	}
}

func TestModifyPlanSkipsDestroyPlan(t *testing.T) {
	r := &ramPolicyResource{client: &alicloudRamClient.Client{}}

	resp := testRunModifyPlan(t, r, tftypes.NewValue(testRamPolicyType(t), nil), nil)

	if len(resp.Diagnostics) != 0 {
		t.Fatalf("expected no diagnostics, got: %v", resp.Diagnostics)
	}
}

func TestModifyPlanSkipsUnconfiguredProvider(t *testing.T) {
	r := &ramPolicyResource{}

	resp := testRunModifyPlan(t, r, testRamPolicyValue(t, testPolicyListValue("P1")), nil)

	if len(resp.Diagnostics) != 0 {
		t.Fatalf("expected no diagnostics, got: %v", resp.Diagnostics)
	}
}

func TestModifyPlanSkipsUnknownPolicyElements(t *testing.T) {
	// Unknown elements reference resources that are created in the same
	// apply, they cannot be validated yet.
	client := &alicloudRamClient.Client{}
	testSeedPolicyExistence(client, map[string]bool{"P1": true})
	r := &ramPolicyResource{client: client}

	resp := testRunModifyPlan(t, r, testRamPolicyValue(t, testUnknownPolicyListValue("P1")), nil)

	if len(resp.Diagnostics) != 0 {
		t.Fatalf("expected no diagnostics, got: %v", resp.Diagnostics)
	}
}

func TestKnownAttachedPolicies(t *testing.T) {
	testCases := []struct {
		name             string
		attachedPolicies types.List
		expected         []string
	}{
		{"null list", types.ListNull(types.StringType), nil},
		{"unknown list", types.ListUnknown(types.StringType), nil},
		{"known policies", testTypesList(t, types.StringValue("P1"), types.StringValue("P2")), []string{"P1", "P2"}},
		{"quoted policy name", testTypesList(t, types.StringValue(`"P1"`)), []string{"P1"}},
		{"null and unknown elements skipped", testTypesList(t, types.StringValue("P1"), types.StringNull(), types.StringUnknown()), []string{"P1"}},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			actual := knownAttachedPolicies(testCase.attachedPolicies)
			if !reflect.DeepEqual(actual, testCase.expected) {
				t.Fatalf("expected %v, got %v", testCase.expected, actual)
			}
		})
	}
}

func TestNewPolicyNames(t *testing.T) {
	testCases := []struct {
		name     string
		plan     types.List
		state    []string
		expected []string
	}{
		{"create without state", testTypesList(t, types.StringValue("P1"), types.StringValue("P2")), nil, []string{"P1", "P2"}},
		{"added policy", testTypesList(t, types.StringValue("P1"), types.StringValue("P2")), []string{"P1"}, []string{"P2"}},
		{"removed only", testTypesList(t, types.StringValue("P1")), []string{"P1", "P2"}, nil},
		{"reordered", testTypesList(t, types.StringValue("P2"), types.StringValue("P1")), []string{"P1", "P2"}, nil},
		{"null plan list", types.ListNull(types.StringType), []string{"P1"}, nil},
		{"unknown elements skipped", testTypesList(t, types.StringValue("P1"), types.StringUnknown()), nil, []string{"P1"}},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			actual := newPolicyNames(testCase.plan, testCase.state)
			if !reflect.DeepEqual(actual, testCase.expected) {
				t.Fatalf("expected %v, got %v", testCase.expected, actual)
			}
		})
	}
}

// testPolicyDetail builds a policy detail for the combine tests.
func testPolicyDetail(name, document string) *policyDetail {
	return &policyDetail{
		PolicyName:     types.StringValue(name),
		PolicyDocument: types.StringValue(document),
	}
}

// testPolicyDocument builds a policy document with a single statement that
// carries the given pad string.
func testPolicyDocument(pad string) string {
	return `{"Version":"1","Statement":[{"Action":["o:*"],"Effect":"Allow","Resource":"*","Pad":"` + pad + `"}]}`
}

// testStatementCount parses a policy document and returns the number of its
// statements.
func testStatementCount(t *testing.T, document string) int {
	t.Helper()
	var data map[string]interface{}
	if err := json.Unmarshal([]byte(document), &data); err != nil {
		t.Fatalf("failed to parse the combined policy document %s: %v", document, err)
	}
	statements, ok := data["Statement"].([]interface{})
	if !ok {
		t.Fatalf("expected a statement list in %s", document)
	}
	return len(statements)
}

func TestCombinePolicyStatements(t *testing.T) {
	t.Run("combines small policies into one document", func(t *testing.T) {
		combined, excluded, errs := combinePolicyStatements([]*policyDetail{
			testPolicyDetail("P1", testPolicyDocument("small1")),
			testPolicyDetail("P2", testPolicyDocument("small2")),
		})
		if len(errs) != 0 {
			t.Fatalf("expected no errors, got: %v", errs)
		}
		if len(excluded) != 0 {
			t.Fatalf("expected no excluded policies, got: %v", excluded)
		}
		if len(combined) != 1 {
			t.Fatalf("expected one combined policy document, got: %v", combined)
		}
		if count := testStatementCount(t, combined[0]); count != 2 {
			t.Fatalf("expected two statements in the combined policy document, got %d", count)
		}
	})

	t.Run("splits into multiple documents when exceeding the maximum length", func(t *testing.T) {
		big := strings.Repeat("x", 5000)
		combined, excluded, errs := combinePolicyStatements([]*policyDetail{
			testPolicyDetail("P1", testPolicyDocument(big)),
			testPolicyDetail("P2", testPolicyDocument(big)),
		})
		if len(errs) != 0 {
			t.Fatalf("expected no errors, got: %v", errs)
		}
		if len(excluded) != 0 {
			t.Fatalf("expected no excluded policies, got: %v", excluded)
		}
		if len(combined) != 2 {
			t.Fatalf("expected two combined policy documents, got: %v", combined)
		}
		for i, document := range combined {
			if count := testStatementCount(t, document); count != 1 {
				t.Fatalf("expected one statement in the combined policy document %d, got %d", i, count)
			}
		}
	})

	t.Run("excludes the policy that exceeds the maximum document length", func(t *testing.T) {
		huge := strings.Repeat("x", 6200)
		combined, excluded, errs := combinePolicyStatements([]*policyDetail{
			testPolicyDetail("P1", testPolicyDocument(huge)),
			testPolicyDetail("P2", testPolicyDocument("small")),
		})
		if len(errs) != 0 {
			t.Fatalf("expected no errors, got: %v", errs)
		}
		if len(excluded) != 1 || excluded[0].PolicyName.ValueString() != "P1" {
			t.Fatalf("expected P1 to be excluded, got: %v", excluded)
		}
		if len(combined) != 1 {
			t.Fatalf("expected one combined policy document, got: %v", combined)
		}
		if count := testStatementCount(t, combined[0]); count != 1 {
			t.Fatalf("expected one statement in the combined policy document, got %d", count)
		}
	})

	t.Run("excludes the policy whose statement expands beyond the maximum length", func(t *testing.T) {
		// Marshaling expands characters such as "<" into "<", so the
		// statement can exceed the maximum length even though the
		// policy document itself does not.
		pad := strings.Repeat("<", 3000)
		combined, excluded, errs := combinePolicyStatements([]*policyDetail{
			testPolicyDetail("P1", testPolicyDocument(pad)),
		})
		if len(errs) != 0 {
			t.Fatalf("expected no errors, got: %v", errs)
		}
		if len(excluded) != 1 || excluded[0].PolicyName.ValueString() != "P1" {
			t.Fatalf("expected P1 to be excluded, got: %v", excluded)
		}
		if len(combined) != 0 {
			t.Fatalf("expected no combined policy documents, got: %v", combined)
		}
	})

	t.Run("skips the policies without statements", func(t *testing.T) {
		combined, excluded, errs := combinePolicyStatements([]*policyDetail{
			testPolicyDetail("P1", `{"Version":"1","Statement":[]}`),
			testPolicyDetail("P2", `{"Version":"1","Statement":null}`),
		})
		if len(errs) != 0 {
			t.Fatalf("expected no errors, got: %v", errs)
		}
		if len(excluded) != 0 {
			t.Fatalf("expected no excluded policies, got: %v", excluded)
		}
		if len(combined) != 0 {
			t.Fatalf("expected no combined policy documents, got: %v", combined)
		}
	})

	t.Run("reports invalid policy documents", func(t *testing.T) {
		_, _, errs := combinePolicyStatements([]*policyDetail{
			testPolicyDetail("P1", "not-json"),
		})
		if len(errs) == 0 {
			t.Fatal("expected errors for the invalid policy document")
		}
	})
}
