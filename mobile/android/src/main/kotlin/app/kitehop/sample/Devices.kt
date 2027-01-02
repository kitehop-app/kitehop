package app.kitehop.sample

import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ColorFilter
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

@Composable
internal fun DeviceMark(peer: Peer, self: Boolean = false) {
    Box(Modifier.size(42.dp).background(palette.surfaceContainerHigh, RoundedCornerShape(13.dp)),
        contentAlignment = Alignment.Center) {
        Mark(if (self) Glyph.Phone else Glyph.Computer)
        if (!self) Box(Modifier.align(Alignment.BottomEnd).size(10.dp)
            .background(if (peer.online) palette.primary else muted, CircleShape)
            .border(1.dp, palette.surfaceContainer, CircleShape))
    }
}

@Composable
private fun DeviceRows(library: Library, peers: List<Peer>, nav: Navigation) {
    Panel {
        peers.forEachIndexed { index, peer ->
            if (index > 0) DividerLine(66)
            val local = peer.id == library.self.id
            val rooms = library.rooms.filter { it.includes(peer.id) }.map { it.title() }
            Entry(library.label(peer), if (local) stringResource(R.string.here) else rooms.joinToString(" · "),
                onClick = { nav.open(Page.Details(peer.id)) }, leading = { DeviceMark(peer, local) },
                end = {
                    if (!local) Text(stringResource(if (peer.online) R.string.online else R.string.away),
                        color = if (peer.online) palette.primary else muted, fontSize = 12.sp)
                    Mark(Glyph.Next, 14, muted)
                })
        }
    }
}

@Composable
internal fun Devices(library: Library, model: SampleModel) {
    val nav = model.nav
    PageTitle(R.string.devices, R.string.add_device) { nav.open(Page.Pair()) }
    Scroll {
        RestoreComputers(library, model)
        Section(R.string.local)
        DeviceRows(library, listOf(library.self), nav)
        Section(R.string.paired)
        DeviceRows(library, library.paired, nav)
        if (library.paired.isEmpty()) {
            Hint(stringResource(R.string.none_paired))
            Primary(R.string.add_device) { nav.open(Page.Pair()) }
        }
    }
}

@Composable
internal fun Members(id: String, library: Library, model: SampleModel) {
    val nav = model.nav
    val room = library.room(id)
    Header(stringResource(if (room?.dissolved == true) R.string.dissolved else R.string.members), nav::back)
    if (room?.available != true) {
        Hint(stringResource(if (room?.primary == true) R.string.unpaired else R.string.awaiting_chat))
        return
    }
    Scroll {
        Entry(room.title(), leading = { Avatar(room.icon, room.primary) })
        if (room.dissolved) {
            Hint(stringResource(R.string.local_history))
        } else {
            DeviceRows(library, library.peers.filter { it == library.self || room.includes(it.id) }, nav)
            Primary(if (room.primary) R.string.add_device else R.string.invite) {
                nav.open(if (room.primary) Page.Pair() else Page.Compose(room.id))
            }
        }
        if (room.allows(ChatAction.Leave)) ChatActions(room, model)
    }
}

@Composable
private fun ChatActions(room: Room, model: SampleModel) {
    var choice by remember(room.id, room.device, room.name, room.dissolved) { mutableStateOf<ChatAction?>(null) }
    val ready = !model.screen.busy && !model.transferring
    fun label(action: ChatAction) = when {
        room.dissolved -> R.string.delete_here
        action == ChatAction.Dissolve -> R.string.dissolve
        else -> R.string.leave_chat
    }
    HorizontalDivider(Modifier.padding(vertical = 16.dp))
    for (action in ChatAction.entries.filter(room::allows)) {
        OutlinedButton({ choice = action }, modifier = Modifier.fillMaxWidth(), enabled = ready,
            colors = ButtonDefaults.outlinedButtonColors(contentColor = palette.error)) {
            Text(stringResource(label(action)))
        }
    }
    choice?.takeIf(room::allows)?.let { action ->
        val details = when {
            room.dissolved -> R.string.delete_here_details
            action == ChatAction.Dissolve -> R.string.dissolve_details
            else -> R.string.leave_details
        }
        AlertDialog(onDismissRequest = { choice = null },
            title = { Text(stringResource(label(action))) },
            text = {
                Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(12.dp)) {
                    Text(room.title(), fontWeight = FontWeight.SemiBold)
                    Text(stringResource(details))
                }
            },
            dismissButton = { TextButton({ choice = null }) { Text(stringResource(R.string.cancel)) } },
            confirmButton = {
                Button({
                    choice = null
                    model.endChat(room, action)
                }, enabled = ready, colors = ButtonDefaults.buttonColors(containerColor = palette.error,
                    contentColor = palette.onError)) { Text(stringResource(label(action))) }
            })
    }
}

@Composable
internal fun DeviceDetails(id: String, library: Library, model: SampleModel) {
    val nav = model.nav
    Header(stringResource(R.string.device_details), nav::back)
    val peer = library.peer(id) ?: return
    var editing by remember(id) { mutableStateOf(false) }
    val local = peer.id == library.self.id
    Scroll {
        Column(Modifier.fillMaxWidth().padding(vertical = 20.dp), horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(8.dp)) {
            DeviceMark(peer, local)
            Text(library.label(peer), fontWeight = FontWeight.Bold, fontSize = 22.sp)
            Hint(stringResource(if (local) R.string.here else if (peer.online) R.string.online else R.string.away))
            SelectionContainer { Hint(peer.id) }
        }
        Panel { Entry(stringResource(R.string.rename), onClick = { editing = true }, leading = { Mark(Glyph.Edit) }) }
        Section(R.string.rooms)
        Panel {
            library.rooms.filter { !it.dissolved && (local || it.includes(id)) }.forEach {
                Entry(it.title(), onClick = { nav.open(Page.Chat(it.id)) },
                    leading = { Avatar(it.icon, it.primary) })
            }
        }
        if (!local) Primary(R.string.invite) { nav.open(Page.Choose(peer.id)) }
    }
    if (editing) {
        var input by remember { mutableStateOf(peer.name) }
        val valid = library.validAlias(peer.id, input)
        AlertDialog(onDismissRequest = { editing = false }, title = { Text(stringResource(R.string.rename)) },
            text = {
                Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Hint(stringResource(R.string.original, peer.original))
                    OutlinedTextField(input, { input = it }, singleLine = true, isError = !valid,
                        label = { Text(stringResource(R.string.device_name)) },
                        supportingText = {
                            if (valid) Hint(input.trim().run { codePointCount(0, length) }.toString() + "/24")
                            else Text(stringResource(R.string.invalid_name))
                        })
                    Hint(stringResource(R.string.local_only))
                    TextButton({ model.rename(id, "") { editing = false } }, enabled = !model.screen.busy) {
                        Text(stringResource(R.string.reset_name))
                    }
                    if (model.screen.error != null) Text(stringResource(R.string.error_action), color = palette.error)
                }
            }, dismissButton = { TextButton({ editing = false }) { Text(stringResource(R.string.cancel)) } },
            confirmButton = {
                TextButton({ model.rename(id, input) { editing = false } }, enabled = valid && !model.screen.busy) {
                    Text(stringResource(R.string.save))
                }
            })
    }
}

@Composable
internal fun Settings(library: Library, model: SampleModel) {
    var dialog by remember { mutableIntStateOf(0) }
    val options = mapOf("system" to R.string.system, "light" to R.string.light, "dark" to R.string.dark)
    val previews = mapOf(Preview.Hidden to R.string.hide_details,
        Preview.Source to R.string.source_only, Preview.Full to R.string.full_preview)
    PageTitle(R.string.settings)
    Scroll {
        Row(Modifier.fillMaxWidth().padding(vertical = 18.dp), verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(13.dp)) {
            Image(painterResource(R.drawable.kitehop), null, Modifier.size(54.dp))
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Image(painterResource(R.drawable.wordmark), "KiteHop", Modifier.width(103.dp),
                    colorFilter = ColorFilter.tint(palette.onSurface))
                Hint(library.self.name)
            }
        }
        Section(R.string.general)
        Panel {
            Entry(stringResource(R.string.notification_preview), note = stringResource(previews.getValue(library.preview)),
                onClick = { dialog = R.string.notification_preview }, leading = { Mark(Glyph.Bell, tint = muted) })
            DividerLine()
            Entry(stringResource(R.string.appearance), note = stringResource(options[model.theme] ?: R.string.system),
                onClick = { dialog = R.string.appearance }, leading = { Mark(Glyph.Moon, tint = muted) })
            DividerLine()
            Entry(stringResource(R.string.rename), onClick = { model.nav.open(Page.Details(library.self.id)) },
                leading = { Mark(Glyph.Phone, tint = muted) })
        }
        Section(R.string.across_devices)
        Panel {
            val change = { if (model.sharing) model.clipboard(false) else dialog = R.string.relay }
            Entry(stringResource(R.string.relay), onClick = change,
                leading = { Mark(Glyph.Relay, tint = muted) }, end = {
                    Switch(model.sharing, null, colors = SwitchDefaults.colors(
                        checkedTrackColor = checkedTrack(night),
                        checkedThumbColor = Color.White,
                    ))
                })
        }
        Hint(stringResource(R.string.relay_hint), Modifier.padding(top = 10.dp))
        if (model.relayPaused) Text(stringResource(R.string.relay_paused), color = palette.error)
        Section(R.string.other)
        Panel {
            Entry(stringResource(R.string.privacy), onClick = { dialog = R.string.privacy },
                leading = { Mark(Glyph.Lock, tint = muted) })
            DividerLine()
            Entry(stringResource(R.string.checks), onClick = { model.nav.open(Page.Checks) },
                leading = { Mark(Glyph.Devices, tint = muted) })
            DividerLine()
            Entry(stringResource(R.string.about), onClick = { dialog = R.string.about },
                leading = { Mark(Glyph.Info, tint = muted) })
        }
    }
    if (dialog == R.string.relay) {
        AlertDialog(onDismissRequest = { dialog = 0 }, title = { Text(stringResource(R.string.enable_relay)) },
            text = { Text(stringResource(R.string.relay_consent), Modifier.verticalScroll(rememberScrollState())) },
            dismissButton = { TextButton({ dialog = 0 }) { Text(stringResource(R.string.cancel)) } },
            confirmButton = { TextButton({ model.clipboard(true); dialog = 0 }) { Text(stringResource(R.string.enable)) } })
    } else if (dialog != 0) {
        AlertDialog(onDismissRequest = { dialog = 0 }, title = { Text(stringResource(dialog)) },
            text = {
                if (dialog == R.string.notification_preview) {
                    Column(Modifier.verticalScroll(rememberScrollState())) {
                        for ((level, label) in previews) Entry(stringResource(label), onClick = {
                            model.selectPreview(level)
                            dialog = 0
                        }, end = { RadioButton(level == library.preview, null) })
                        Hint(stringResource(R.string.preview_hint))
                    }
                } else if (dialog == R.string.appearance) {
                    Column {
                        for ((key, label) in options) Entry(stringResource(label), onClick = {
                            model.changeTheme(key)
                            dialog = 0
                        }, end = { RadioButton(model.theme == key, null) })
                    }
                } else Text(stringResource(if (dialog == R.string.privacy) R.string.privacy_info else R.string.about_info))
            }, confirmButton = { TextButton({ dialog = 0 }) { Text(stringResource(R.string.done)) } })
    }
}

@Composable
internal fun Checks(model: SampleModel, now: Snapshot) {
    val screen = model.screen
    Header(stringResource(R.string.checks), model.nav::back)
    Scroll {
        Section(R.string.local)
        Text(stringResource(R.string.sqlite_ok))
        Text(stringResource(R.string.identity, now.port))
        SelectionContainer { Hint(now.id) }
        Text(when {
            now.online > 0 -> stringResource(R.string.secure, now.online)
            screen.connected -> stringResource(R.string.offline)
            else -> stringResource(R.string.wait_secure)
        })
        if (!now.grouped) {
            Primary(R.string.add_device) { model.nav.open(Page.Pair()) }
            return@Scroll
        }
        if (now.online == 0) Addresses(screen, R.string.connect, model::connect)
        Section(R.string.receive)
        val incoming = screen.incoming
        if (incoming == null) Hint(stringResource(R.string.receive_hint)) else {
            SelectionContainer { Text(incoming.text + "\n" + incoming.author + "\n" + incoming.id) }
            if (incoming == screen.checked) Text(stringResource(R.string.verified))
            else Primary(R.string.reopen, !screen.busy) { model.verify(incoming) }
        }
        Section(R.string.send_back)
        var text by remember { mutableStateOf("") }
        OutlinedTextField(text, { if (it.toByteArray().size <= 1024) text = it },
            label = { Text(stringResource(R.string.test_message)) })
        Primary(R.string.send, now.online > 0 && !screen.busy && text.isNotBlank()) { model.send(text) }
        screen.sent?.let { SelectionContainer { Hint(it.text + "\n" + it.id) } }
    }
}
