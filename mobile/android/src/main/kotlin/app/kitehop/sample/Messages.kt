package app.kitehop.sample

import android.app.DatePickerDialog
import android.text.format.Formatter
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.lazy.grid.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.*
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import java.time.LocalDate

@Composable
internal fun ColumnScope.Conversation(id: String, model: SampleModel, library: Library, choose: (Document) -> Unit) {
    val nav = model.nav
    val room = library.room(id)
    if (room == null) {
        Header(stringResource(R.string.messages), nav::back)
        Hint(stringResource(R.string.opening))
        return
    }
    val count = if (room.primary) library.peers.size else room.members.size + 1
    val detail = if (room.dissolved) stringResource(R.string.dissolved)
        else stringResource(if (room.primary) R.string.all_members else R.string.count, count)
    Header(room.title(), nav::back, if (room.available) detail else null,
        if (room.available) { { nav.open(Page.Members(id)) } } else null) {
        Action(Glyph.Search, R.string.search) { nav.open(Page.Search(id)) }
        if (room.writable || room.primary) Action(Glyph.Plus, if (room.primary) R.string.add_device else R.string.invite) {
            nav.open(if (room.primary) Page.Pair() else Page.Compose(id))
        }
    }
    HorizontalDivider()
    if (!room.available) {
        Scroll {
            Hint(stringResource(if (room.primary) R.string.unpaired else R.string.awaiting_chat),
                Modifier.padding(vertical = 24.dp))
            if (room.primary) Primary(R.string.add_device) { nav.open(Page.Pair()) }
        }
        return
    }
    Box(Modifier.weight(1f)) { Records(Query(id), model, library, choose, conversation = true) }
    if (!room.writable) return
    val draft = nav.drafts[room.draftKey].orEmpty()
    val busy = model.screen.busy
    Row(Modifier.fillMaxWidth().padding(vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(7.dp)) {
        Action(Glyph.Attach, R.string.attach, !busy && !model.transferring, filled = true) { choose(Document(id, room.device)) }
        Field(draft, { if (it.toByteArray().size <= 1048576) nav.drafts[room.draftKey] = it },
            stringResource(R.string.send_to, room.title()), Modifier.weight(1f), 5)
        val enabled = !busy && draft.isNotBlank()
        IconButton({ model.post(room, draft) }, enabled = enabled,
            modifier = Modifier.background(if (enabled) palette.primary else palette.surfaceContainerHigh, CircleShape)) {
            Mark(Glyph.Send, tint = if (enabled) palette.onPrimary else muted, label = stringResource(R.string.send))
        }
    }
}

@Composable
private fun Field(value: String, update: (String) -> Unit, hint: String, modifier: Modifier, lines: Int = 1) {
    BasicTextField(value, update, modifier.clip(RoundedCornerShape(21.dp)).background(palette.surfaceContainerHigh)
        .semantics { contentDescription = hint }.padding(horizontal = 14.dp, vertical = 12.dp),
        textStyle = MaterialTheme.typography.bodyLarge.copy(color = palette.onSurface),
        singleLine = lines == 1, maxLines = lines, cursorBrush = SolidColor(palette.primary)) { field ->
        Box {
            if (value.isEmpty()) Text(hint, color = muted, maxLines = 1, overflow = TextOverflow.Ellipsis)
            field()
        }
    }
}

private val labels = mapOf(Category.File to R.string.files, Category.Media to R.string.media,
    Category.Link to R.string.links, Category.Music to R.string.music)

@Composable
internal fun Search(page: Page.Search, model: SampleModel, library: Library, choose: (Document) -> Unit) {
    val query = page.query
    val room = query.scope?.let { library.room(it) }
    val context = LocalContext.current
    var chooseDay by remember { mutableStateOf(false) }
    if (chooseDay) DisposableEffect(context) {
        val date = query.day ?: LocalDate.now()
        val dialog = DatePickerDialog(context, { _, y, m, day ->
            page.query = page.query.copy(day = LocalDate.of(y, m + 1, day))
        }, date.year, date.monthValue - 1, date.dayOfMonth).apply {
            datePicker.minDate = 0
            datePicker.maxDate = System.currentTimeMillis()
            setOnDismissListener { chooseDay = false }
            show()
        }
        onDispose {
            dialog.setOnDismissListener(null)
            dialog.dismiss()
        }
    }
    Header(room?.title() ?: stringResource(R.string.search), model.nav::back)
    Column(Modifier.fillMaxWidth().background(palette.surfaceContainerHigh, RoundedCornerShape(16.dp))
        .border(1.dp, palette.primary, RoundedCornerShape(16.dp)).padding(horizontal = 9.dp)) {
        if (query.category != null || query.day != null) {
            Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                if (query.category != null) Token(stringResource(labels.getValue(query.category))) {
                    page.query = query.copy(category = null)
                }
                if (query.day != null) Token(query.day.toString()) { page.query = query.copy(day = null) }
            }
        }
        Row(verticalAlignment = Alignment.CenterVertically) {
            Mark(Glyph.Search, 19, muted)
            Field(query.term, { if (it.toByteArray().size <= 2048) page.query = query.copy(term = it) },
                stringResource(R.string.keyword), Modifier.weight(1f))
            if (query.term.isNotEmpty()) Action(Glyph.Close, R.string.clear) { page.query = query.copy(term = "") }
        }
    }
    Row(Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.SpaceBetween) {
        for ((kind, label) in labels) SearchFilter(label, kind == query.category) {
            page.query = query.copy(category = if (kind == query.category) null else kind)
        }
        SearchFilter(R.string.date, query.day != null) { chooseDay = true }
    }
    HorizontalDivider()
    Records(query, model, library, choose, conversation = false)
}

@Composable
private fun SearchFilter(label: Int, active: Boolean, onClick: () -> Unit) {
    TextButton(onClick, modifier = Modifier.padding(horizontal = 2.dp).semantics { selected = active },
        shape = CircleShape,
        colors = ButtonDefaults.textButtonColors(
            containerColor = if (active) palette.primaryContainer else Color.Transparent,
            contentColor = if (active) palette.onPrimaryContainer else muted,
        )) {
        Text(stringResource(label), fontWeight = if (active) FontWeight.SemiBold else FontWeight.Medium)
    }
}

@Composable
private fun Token(label: String, remove: () -> Unit) {
    InputChip(selected = true, onClick = remove, label = { Text(label) },
        trailingIcon = { Mark(Glyph.Close, 14, label = stringResource(R.string.remove_filter, label)) },
        colors = InputChipDefaults.inputChipColors(selectedContainerColor = palette.surfaceContainerHighest,
            selectedLabelColor = palette.onSurface))
}

@Composable
private fun Records(query: Query, model: SampleModel, library: Library, choose: (Document) -> Unit,
                    conversation: Boolean) {
    val screen = model.screen
    val result = screen.results?.takeIf { it.query == query }
    var open by remember(query) { mutableStateOf<String?>(null) }
    if (screen.readFailed && result == null) {
        Primary(R.string.retry) { model.watch(query) }
        return
    }
    if (result == null) {
        LinearProgressIndicator(Modifier.fillMaxWidth())
        return
    }
    val rows = result.rows
    if (rows.isEmpty()) {
        Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
            Hint(stringResource(if (conversation) R.string.empty_chat else R.string.no_results))
        }
        return
    }
    if (query.category == Category.Media) {
        LazyVerticalGrid(GridCells.Adaptive(100.dp), horizontalArrangement = Arrangement.spacedBy(4.dp),
            verticalArrangement = Arrangement.spacedBy(4.dp)) {
            items(rows, key = { it.key }) { item ->
                val room = library.room(item.room) ?: return@items
                Column(Modifier.clip(RoundedCornerShape(12.dp)).clickable { open = item.key }) {
                    Picture(model, item, result.file(item), 320, Modifier.fillMaxWidth().aspectRatio(1f))
                    Text(if (query.scope == null) room.title() else item.file, color = muted, fontSize = 12.sp,
                        maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
            item(span = { GridItemSpan(maxLineSpan) }) { More(model, result) }
        }
    } else {
        val state = rememberLazyListState()
        LaunchedEffect(query) { state.scrollToItem(0) }
        LazyColumn(Modifier.fillMaxSize(), state = state, reverseLayout = conversation) {
            items(rows, key = { it.key }) { item ->
                val room = library.room(item.room) ?: return@items
                val author = result.author(item)
                if (conversation) {
                    Bubble(model, room, item, author, result.file(item)) { open = item.key }
                } else {
                    val source = if (query.scope == null) room.title() + " · " + author else author
                    Entry(item.file.ifBlank { item.text }, source, onClick = { open = item.key },
                        leading = { Mark(if (item.file.isBlank()) Glyph.Messages else Glyph.File, tint = palette.primary) },
                        end = { Hint(stamp(item.time)) })
                    DividerLine(45)
                }
            }
            item { More(model, result) }
        }
    }
    rows.firstOrNull { it.key == open }?.let { item ->
        val room = library.room(item.room) ?: return@let
        val info = result.file(item)
        AlertDialog(onDismissRequest = { open = null },
            title = {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text(item.file.ifBlank { room.title() }, Modifier.weight(1f), maxLines = 3,
                        overflow = TextOverflow.Ellipsis)
                    Box {
                        var menu by remember(item.key) { mutableStateOf(false) }
                        Action(Glyph.More, R.string.message_actions) { menu = true }
                        MessageMenu(model, room, item, info, menu, { menu = false })
                    }
                }
            },
            text = {
                Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    Hint(room.title() + " · " + result.author(item) + " · " + stamp(item.time))
                    if (item.file.isNotEmpty()) {
                        Picture(model, item, info, 1280, Modifier.fillMaxWidth().heightIn(max = 360.dp))
                        FileMeta(info, room)
                    }
                    MessageText(item.text, palette.onSurface, selectable = true)
                    if (screen.error != null) Text(stringResource(screen.error), color = palette.error)
                }
            }, confirmButton = {
                if (item.file.isNotEmpty() && (room.writable || info?.ready == true)) {
                    TextButton({
                        if (info?.ready == true) choose(Document(room.id, room.device, item))
                        else model.fetch(room, item)
                    }, enabled = !screen.busy && !model.transferring && info != null && !info.transferring) {
                        Text(stringResource(if (info?.ready == true) R.string.export_file else fileStatus(info)))
                    }
                }
            }, dismissButton = { TextButton({ open = null }) { Text(stringResource(R.string.done)) } })
    }
}

@Composable
private fun More(model: SampleModel, result: Results) {
    when {
        model.screen.reading -> LinearProgressIndicator(Modifier.fillMaxWidth())
        model.screen.readFailed -> Primary(R.string.retry) { model.watch(result.query) }
        result.more -> TextButton({ model.more(result.query) }, Modifier.fillMaxWidth()) {
            Text(stringResource(R.string.older))
        }
    }
}

private fun fileStatus(info: FileInfo?) = when {
    info == null -> R.string.file_unavailable
    info.ready -> R.string.ready
    info.status == "downloading" -> R.string.downloading
    info.status == "waiting" -> R.string.waiting_file
    else -> R.string.download
}

@Composable
private fun FileMeta(info: FileInfo?, room: Room) {
    val size = info?.size?.let { Formatter.formatShortFileSize(LocalContext.current, it) }
    val state = if (room.dissolved && info?.ready != true) R.string.no_local_copy else fileStatus(info)
    Hint(listOfNotNull(size, stringResource(state)).joinToString(" · "))
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun Bubble(model: SampleModel, room: Room, item: Record, author: String, info: FileInfo?, open: () -> Unit) {
    val mine = item.author == room.device
    val file = item.file.isNotBlank()
    val outgoingText = mine && !file
    Column(Modifier.fillMaxWidth().padding(vertical = 10.dp),
        horizontalAlignment = if (mine) Alignment.End else Alignment.Start) {
        Row(Modifier.padding(vertical = 7.dp), horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically) {
            Mark(if (mine) Glyph.Phone else Glyph.Computer, 16, if (mine) palette.primary else muted)
            Text(author, Modifier.widthIn(max = 185.dp), fontWeight = FontWeight.Medium,
                maxLines = 1, overflow = TextOverflow.Ellipsis)
            Hint(stamp(item.time))
        }
        val shape = RoundedCornerShape(19.dp, 19.dp, if (mine) 4.dp else 19.dp, if (mine) 19.dp else 4.dp)
        Box {
            var menu by remember(item.key) { mutableStateOf(false) }
            Column(Modifier.widthIn(max = 306.dp).clip(shape)
                .background(if (outgoingText) outgoingBubble(night) else palette.surfaceContainerHigh)
                .combinedClickable(onClick = open, onLongClickLabel = stringResource(R.string.message_actions),
                    onLongClick = { menu = true })
                .padding(horizontal = 14.dp, vertical = 11.dp)) {
                if (file) {
                    Picture(model, item, info, 540, Modifier.width(220.dp).heightIn(max = 220.dp).clip(RoundedCornerShape(9.dp)))
                    Text(item.file, fontWeight = FontWeight.Medium, maxLines = 3, overflow = TextOverflow.Ellipsis)
                    FileMeta(info, room)
                }
                MessageText(item.text, if (outgoingText) Color.White else palette.onSurface, selectable = false)
            }
            MessageMenu(model, room, item, info, menu, { menu = false }, select = open)
        }
    }
}

@Composable
private fun Picture(model: SampleModel, item: Record, info: FileInfo?, pixels: Int, modifier: Modifier) {
    val available = item.picture && info?.ready == true && (info.size ?: Long.MAX_VALUE) <= 24_000_000
    var image by remember(item.key, available, pixels) { mutableStateOf<ImageBitmap?>(null) }
    if (available) DisposableEffect(item.key, pixels) {
        val cancel = model.preview(item, pixels) { image = it }
        onDispose { cancel.run() }
    }
    val bitmap = image
    if (bitmap != null) Image(bitmap, item.file, modifier,
        contentScale = if (pixels == 320) ContentScale.Crop else ContentScale.Fit)
    else if (pixels == 320) {
        Box(modifier.background(palette.surfaceContainerHigh), contentAlignment = Alignment.Center) {
            Mark(Glyph.Media, 28, muted, item.file)
        }
    }
}
