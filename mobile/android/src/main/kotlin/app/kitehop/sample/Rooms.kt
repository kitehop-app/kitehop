package app.kitehop.sample

import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.*
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.format.FormatStyle

@Composable
internal fun Room.title() = if (primary) stringResource(R.string.all_devices) else name

@Composable
internal fun stamp(time: Long): String {
    val date = Instant.ofEpochMilli(time).atZone(ZoneId.systemDefault())
    val today = LocalDate.now()
    return when (date.toLocalDate()) {
        today -> date.format(DateTimeFormatter.ofLocalizedTime(FormatStyle.SHORT))
        today.minusDays(1) -> stringResource(R.string.yesterday)
        else -> date.format(DateTimeFormatter.ofLocalizedDate(FormatStyle.SHORT))
    }
}

private enum class Symbol(val key: String, val glyph: Glyph, val label: Int, val dark: Long, val light: Long) {
    Home("home", Glyph.Home, R.string.home, 0xffffc86b, 0xff8a5100),
    Work("briefcase", Glyph.Work, R.string.work, 0xffa8c7ff, 0xff315b98),
    School("school", Glyph.Study, R.string.school, 0xffcdb4ff, 0xff68419b),
    Chat("chat", Glyph.Messages, R.string.chat, 0xff92dfcb, 0xff176657),
    Star("star", Glyph.Star, R.string.star, 0xffffdd81, 0xff8f5702),
    Heart("heart", Glyph.Heart, R.string.heart, 0xffffa8bc, 0xff9e3357),
    Folder("folder", Glyph.Folder, R.string.folder, 0xffffc86b, 0xff8a5100),
    Travel("travel", Glyph.Travel, R.string.travel, 0xffa8c7ff, 0xff315b98),
    Camera("camera", Glyph.Camera, R.string.camera, 0xff92dfcb, 0xff176657),
    Game("game", Glyph.Game, R.string.game, 0xff92dfcb, 0xff176657),
    Music("music", Glyph.Music, R.string.music, 0xffcdb4ff, 0xff68419b),
    Coffee("coffee", Glyph.Coffee, R.string.coffee, 0xffffa8bc, 0xff9e3357),
    Book("book", Glyph.Book, R.string.book, 0xffa8c7ff, 0xff315b98),
    Rocket("rocket", Glyph.Rocket, R.string.rocket, 0xffcdb4ff, 0xff68419b),
}

@Composable
internal fun Avatar(key: String, primary: Boolean = false, size: Int = 44) {
    val icon = Symbol.entries.firstOrNull { it.key == key } ?: Symbol.Chat
    val color = Color(if (night) icon.dark else icon.light)
    val gradient = if (primary) listOf(Color(0xffffdc92), Color(0xffffbe58))
        else List(2) { color.copy(alpha = .15f) }
    Box(Modifier.size(size.dp).background(Brush.linearGradient(gradient), RoundedCornerShape((size / 3).dp)),
        contentAlignment = Alignment.Center) {
        Mark(if (primary) Glyph.Devices else icon.glyph, size / 2, if (primary) Color(0xff322107) else color)
    }
}

@Composable
internal fun Rooms(library: Library, nav: Navigation) {
    var menu by remember { mutableStateOf(false) }
    Box {
        PageTitle(R.string.messages, R.string.chat_actions) { menu = true }
        Box(Modifier.align(Alignment.BottomEnd)) {
            DropdownMenu(menu, { menu = false }, containerColor = palette.surfaceContainer) {
                DropdownMenuItem({ Text(stringResource(R.string.create)) },
                    { menu = false; nav.open(Page.Compose(null)) }, leadingIcon = { Mark(Glyph.Messages) })
                DropdownMenuItem({ Text(stringResource(R.string.invite)) },
                    { menu = false; nav.open(Page.Choose()) }, leadingIcon = { Mark(Glyph.Devices) })
            }
        }
    }
    Row(Modifier.padding(top = 4.dp, bottom = 10.dp).fillMaxWidth().clip(RoundedCornerShape(14.dp))
        .background(palette.surfaceContainerHigh).clickable { nav.open(Page.Search(null)) }.padding(13.dp),
        horizontalArrangement = Arrangement.spacedBy(9.dp), verticalAlignment = Alignment.CenterVertically) {
        Mark(Glyph.Search, 19, muted)
        Text(stringResource(R.string.search), color = muted, fontSize = 15.sp)
    }
    LazyColumn {
        items(library.rooms, key = { it.id }) { room ->
            val latest = room.latest
            val draft = nav.drafts[room.draftKey]
            val summary = when {
                room.dissolved -> stringResource(R.string.dissolved)
                room.incoming -> stringResource(R.string.awaiting_chat)
                !draft.isNullOrBlank() -> stringResource(R.string.draft, draft)
                !room.available -> stringResource(if (room.primary) R.string.unpaired else R.string.awaiting_chat)
                latest == null -> stringResource(R.string.empty_chat)
                else -> listOf(room.lastAuthor, latest.file.ifBlank { latest.text })
                    .filter { it.isNotBlank() }.joinToString(" · ")
            }
            Row(Modifier.fillMaxWidth().clickable { nav.open(Page.Chat(room.id)) }.padding(vertical = 18.dp),
                verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(14.dp)) {
                Avatar(room.icon, room.primary, 54)
                Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(5.dp)) {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                        Row(Modifier.weight(1f), verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                            Text(room.title(), Modifier.weight(1f, fill = false), fontSize = 17.sp,
                                fontWeight = FontWeight.SemiBold, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            if (room.primary) Mark(Glyph.Pin, 14, muted, stringResource(R.string.pinned))
                        }
                        if (latest != null) Hint(stamp(latest.time))
                    }
                    Text(summary, fontSize = 14.sp, color = muted, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
            DividerLine(68)
        }
    }
}

@Composable
internal fun Choose(library: Library, nav: Navigation, peer: String?) {
    Header(stringResource(R.string.invite), nav::back)
    Scroll {
        Text(stringResource(R.string.choose_chat), Modifier.padding(vertical = 20.dp),
            fontSize = 24.sp, fontWeight = FontWeight.SemiBold)
        val rooms = library.rooms.filter { !it.primary && it.writable && (peer == null || it.canInvite(peer)) }
        rooms.forEach { room ->
            Entry(room.title(), library.peers.filter { it.id == library.self.id || room.includes(it.id) }
                .joinToString(" · ") { library.label(it) },
                onClick = { nav.open(Page.Compose(room.id, peer)) }, leading = { Avatar(room.icon) })
            DividerLine()
        }
        if (rooms.isEmpty()) Hint(stringResource(R.string.no_chats))
        Primary(R.string.create) { nav.open(Page.Compose(null, peer)) }
    }
}

@Composable
internal fun ComposeRoom(page: Page.Compose, model: SampleModel, library: Library) {
    val nav = model.nav
    val room = page.id?.let { library.room(it) }
    val editing = page.id == null
    val title = if (editing) stringResource(R.string.create) else stringResource(R.string.invite)
    Header(title, nav::back)
    if (!editing && (room == null || room.primary || !room.writable)) {
        Hint(stringResource(R.string.no_chats))
        return
    }
    val eligible = library.paired.filter { room?.canInvite(it.id) != false }
    val selected = eligible.filter { it.id in page.selection }
    var confirm by remember { mutableStateOf(false) }
    val name = room?.title() ?: page.name.trim()
    val valid = !model.screen.busy && if (editing) name.isNotEmpty() && name == clean(name) && name.toByteArray().size <= 128
        else selected.isNotEmpty()
    Column(Modifier.fillMaxSize()) {
        Column(Modifier.weight(1f).verticalScroll(rememberScrollState())) {
            if (editing) {
                OutlinedTextField(page.name, { page.name = it }, label = { Text(stringResource(R.string.chat_name)) },
                    modifier = Modifier.fillMaxWidth(), singleLine = true, shape = RoundedCornerShape(16.dp))
                Section(R.string.icon)
                FlowRow(Modifier.fillMaxWidth().selectableGroup(), maxItemsInEachRow = 7,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                    verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Symbol.entries.forEach { symbol ->
                        val current = page.icon == symbol.key
                        val description = stringResource(symbol.label)
                        Box(Modifier.clip(RoundedCornerShape(17.dp))
                            .border(2.dp, if (current) palette.primary else Color.Transparent, RoundedCornerShape(17.dp))
                            .semantics { contentDescription = description }
                            .selectable(current, role = Role.RadioButton) { page.icon = symbol.key }
                            .padding(4.dp)) { Avatar(symbol.key) }
                    }
                }
            } else {
                Entry(name, leading = { Avatar(requireNotNull(room).icon) })
            }
            Section(R.string.pick)
            Panel {
                eligible.forEach { peer ->
                    val checked = peer.id in page.selection
                    val select = {
                        page.selection = if (checked) page.selection - peer.id else page.selection + peer.id
                    }
                    Entry(library.label(peer), stringResource(if (peer.online) R.string.online else R.string.queued),
                        onClick = select, leading = { DeviceMark(peer) },
                        end = { Checkbox(checked, null) })
                    DividerLine()
                }
                Entry(stringResource(R.string.add_device), stringResource(R.string.pair_then_invite),
                    onClick = { nav.open(Page.Pair()) }, leading = { Mark(Glyph.Plus, tint = palette.primary) })
            }
            if (room != null && room.pending.isNotEmpty()) {
                Section(R.string.pending_invites)
                Hint(library.paired.filter { it.id in room.pending }.joinToString(" · ") { library.label(it) })
            }
        }
        Primary(if (editing) R.string.create else R.string.invite, valid) { confirm = true }
    }
    if (confirm) {
        val deviceNames = selected.joinToString("\n") { it.name + " · " + it.id.take(10) }
        AlertDialog(onDismissRequest = { confirm = false },
            title = { Text(name, maxLines = 3, overflow = TextOverflow.Ellipsis) },
            text = {
                Column(Modifier.verticalScroll(rememberScrollState())) {
                    Text(deviceNames)
                    Text(stringResource(when {
                        selected.isEmpty() -> R.string.local_chat
                        editing -> R.string.create_scope
                        else -> R.string.invite_scope
                    }), Modifier.padding(top = 10.dp))
                }
            }, dismissButton = { TextButton({ confirm = false }) { Text(stringResource(R.string.cancel)) } },
            confirmButton = {
                TextButton({
                    confirm = false
                    model.submit(room, name, page.icon, selected.map { it.id }.toSet()) {
                        if (nav.page === page) nav.chat(it)
                    }
                }, enabled = valid) { Text(title) }
            })
    }
}
