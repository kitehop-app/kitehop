package app.kitehop.sample

import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.res.stringResource

@Composable
internal fun RestoreComputers(library: Library, model: SampleModel) {
    val owner = library.self.id
    val ready = !model.screen.busy && !library.removed
    for (plan in model.screen.restores) {
        if (plan.replacement == owner) continue
        val replacement = library.peer(plan.replacement) ?: continue
        key(owner, plan.replacement, plan.state) {
            RestoreComputer(library, model, plan, replacement, ready)
        }
    }
}

@Composable
private fun RestoreComputer(library: Library, model: SampleModel, plan: RestorePlan, replacement: Peer, ready: Boolean) {
    val owner = library.self.id
    var previous by remember { mutableStateOf<String?>(null) }
    var selected by remember { mutableStateOf(emptySet<String>()) }
    val choices = plan.options.filter { library.peer(it.id)?.online == false }
    val prior = choices.singleOrNull { it.id == previous }
    val rooms = library.rooms.filter { it.writable && prior != null && it.id in prior.rooms }
    val allowed = rooms.map { it.id }.toSet()
    var confirming by remember(prior, allowed, plan.blocked) { mutableStateOf(false) }
    LaunchedEffect(prior, allowed, plan.blocked) {
        if (prior == null || plan.blocked) previous = null
        selected = selected.intersect(allowed)
    }
    Section(R.string.computer_replace)
    Text(library.label(replacement))
    if (plan.state == "complete") {
        Hint(stringResource(R.string.restore_completed))
        Primary(R.string.dismiss_restore, ready) { model.chooseComputer(owner, plan, null, emptySet()) }
    } else if (plan.state == "choose") {
        if (plan.blocked || choices.isEmpty()) Hint(stringResource(R.string.restore_paused))
        else {
            Panel {
                choices.forEach { option ->
                    Entry(library.label(requireNotNull(library.peer(option.id))),
                        onClick = { previous = option.id; selected = emptySet(); confirming = false },
                        end = { RadioButton(option == prior, null) })
                }
            }
            if (prior != null) {
                if (rooms.isNotEmpty()) {
                    Hint(stringResource(R.string.restore_groups))
                    Panel {
                        for (room in rooms) Entry(room.title(),
                            onClick = { selected = if (room.id in selected) selected - room.id else selected + room.id },
                            end = { Checkbox(room.id in selected, null) })
                    }
                }
                val canSubmit = ready && allowed.containsAll(selected)
                Primary(R.string.confirm_replace, canSubmit) { confirming = true }
                if (confirming) AlertDialog(
                    onDismissRequest = { confirming = false },
                    title = { Text(library.label(requireNotNull(library.peer(prior.id)))) },
                    text = { Text(stringResource(R.string.restore_confirm)) },
                    confirmButton = {
                        TextButton(onClick = {
                            confirming = false
                            model.chooseComputer(owner, plan, prior, selected)
                        }, enabled = canSubmit) { Text(stringResource(R.string.confirm_replace)) }
                    },
                    dismissButton = {
                        TextButton(onClick = { confirming = false }) { Text(stringResource(R.string.cancel)) }
                    })
            }
        }
        OutlinedButton(onClick = { model.chooseComputer(owner, plan, null, emptySet()) }, enabled = ready) {
            Text(stringResource(R.string.computer_keep))
        }
    } else Hint(stringResource(if (plan.blocked) R.string.restore_paused else R.string.restore_progress))
}
