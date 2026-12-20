package dev.aura.mobile

import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.OperationDataParser
import dev.aura.mobile.protocol.WorkflowProposalItem
import dev.aura.mobile.protocol.WorkflowRunItem
import dev.aura.mobile.ui.state.OperationsHubState
import dev.aura.mobile.ui.state.OperationsHubTab
import dev.aura.mobile.ui.state.WorkflowProposalAction
import dev.aura.mobile.ui.state.workflowProposalActionsFor
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class OperationsHubWorkflowProposalTest {

    @Test
    fun pendingAndProposedProposalsExposeApproveAndRejectActions() {
        val pendingStatuses = listOf("pending", "PENDING", " pending ", "proposed", "PROPOSED", " Proposed ")
        for (status in pendingStatuses) {
            val proposal = WorkflowProposalItem(id = "prop_1", name = "nightly-audit", status = status)
            assertTrue("Expected $status to be awaiting decision", proposal.isPendingDecision)
            assertEquals(
                listOf(
                    WorkflowProposalAction.INSPECT,
                    WorkflowProposalAction.REJECT,
                    WorkflowProposalAction.APPROVE,
                ),
                workflowProposalActionsFor(proposal),
            )
        }
    }

    @Test
    fun decidedAndUnknownProposalsExposeInspectActionOnly() {
        val decidedStatuses = listOf("approved", "APPROVED", "rejected", "REJECTED", "expired", "EXPIRED", "", "cancelled")
        for (status in decidedStatuses) {
            val proposal = WorkflowProposalItem(id = "prop_2", name = "deploy-prod", status = status)
            assertFalse("Expected $status not to be awaiting decision", proposal.isPendingDecision)
            assertEquals(
                listOf(WorkflowProposalAction.INSPECT),
                workflowProposalActionsFor(proposal),
            )
        }
    }

    @Test
    fun workflowsTabAndHubBadgesExcludeDecidedProposalsAndCompletedRuns() {
        val state = OperationsHubState(
            workflowProposals = listOf(
                WorkflowProposalItem(id = "prop_pending", name = "Pending", status = "pending"),
                WorkflowProposalItem(id = "prop_proposed", name = "Proposed", status = "proposed"),
                WorkflowProposalItem(id = "prop_approved", name = "Approved", status = "approved"),
                WorkflowProposalItem(id = "prop_rejected", name = "Rejected", status = "rejected"),
                WorkflowProposalItem(id = "prop_expired", name = "Expired", status = "expired"),
            ),
            workflowRuns = listOf(
                WorkflowRunItem(id = "run_wait_flag", workflowName = "release", status = "running", waitingApproval = true),
                WorkflowRunItem(id = "run_wait_status", workflowName = "migrate", status = "waiting_approval"),
                WorkflowRunItem(id = "run_done", workflowName = "backup", status = "succeeded"),
                WorkflowRunItem(id = "run_running", workflowName = "sync", status = "running"),
            ),
        )

        assertEquals(4, state.tabBadgeCount(OperationsHubTab.WORKFLOWS))
        assertEquals(4, state.badgeCount)
    }

    @Test
    fun workflowsTabBadgeIsZeroWhenAllProposalsAreDecidedAndNoRunsAwaitApproval() {
        val state = OperationsHubState(
            workflowProposals = listOf(
                WorkflowProposalItem(id = "prop_1", name = "Approved", status = "approved"),
                WorkflowProposalItem(id = "prop_2", name = "Rejected", status = "rejected"),
                WorkflowProposalItem(id = "prop_3", name = "Expired", status = "expired"),
            ),
            workflowRuns = listOf(
                WorkflowRunItem(id = "run_1", workflowName = "deploy", status = "succeeded"),
                WorkflowRunItem(id = "run_2", workflowName = "audit", status = "cancelled"),
            ),
        )

        assertEquals(0, state.tabBadgeCount(OperationsHubTab.WORKFLOWS))
        assertEquals(0, state.badgeCount)
    }

    @Test
    fun parsedProposalsFromServerStatusesGateActionsCorrectly() {
        val parsed = OperationDataParser.parseWorkflowProposals(
            AuraWireJson.parseToJsonElement(
                """{"rows":[
                    {"id":"prop_a","name":"nightly","goal":"Audit","status":"proposed"},
                    {"id":"prop_b","name":"release","goal":"Ship","status":"approved"},
                    {"id":"prop_c","name":"cleanup","goal":"Prune","status":"rejected"},
                    {"id":"prop_d","name":"stale","goal":"Old","status":"expired"}
                ]}""",
            ),
        )

        assertEquals(4, parsed.size)
        assertEquals(
            listOf(WorkflowProposalAction.INSPECT, WorkflowProposalAction.REJECT, WorkflowProposalAction.APPROVE),
            workflowProposalActionsFor(parsed[0]),
        )
        assertEquals(listOf(WorkflowProposalAction.INSPECT), workflowProposalActionsFor(parsed[1]))
        assertEquals(listOf(WorkflowProposalAction.INSPECT), workflowProposalActionsFor(parsed[2]))
        assertEquals(listOf(WorkflowProposalAction.INSPECT), workflowProposalActionsFor(parsed[3]))
    }
}
