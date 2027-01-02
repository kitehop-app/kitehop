package app.kitehop.sample

import android.graphics.Color.TRANSPARENT
import android.os.Build
import android.os.Bundle
import android.view.WindowManager.LayoutParams.FLAG_SECURE
import androidx.activity.ComponentActivity
import androidx.activity.SystemBarStyle
import androidx.activity.compose.BackHandler
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import androidx.core.view.WindowCompat
import androidx.lifecycle.ViewModelProvider
import kotlinx.coroutines.delay

class MainActivity : ComponentActivity() {
    private val model by lazy { ViewModelProvider(this)[SampleModel::class.java] }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val clear = SystemBarStyle.auto(TRANSPARENT, TRANSPARENT)
        enableEdgeToEdge(statusBarStyle = clear, navigationBarStyle = clear)
        // The app draws its own solid canvas behind both bars, including 3-button navigation.
        if (Build.VERSION.SDK_INT >= 29) window.isNavigationBarContrastEnforced = false
        setContent {
            val secure = model.screen.snapshot?.step in setOf("code", "confirm", "digits", "matched")
            DisposableEffect(secure) {
                if (secure) window.addFlags(FLAG_SECURE)
                onDispose { if (secure) window.clearFlags(FLAG_SECURE) }
            }
            val dark = when (model.theme) {
                "dark" -> true
                "light" -> false
                else -> isSystemInDarkTheme()
            }
            SideEffect {
                val controller = WindowCompat.getInsetsController(window, window.decorView)
                controller.isAppearanceLightStatusBars = !dark
                controller.isAppearanceLightNavigationBars = !dark
            }
            MaterialTheme(colorScheme = remember(dark) { colors(dark) }) {
                Surface(Modifier.fillMaxSize()) { KiteHop(model) }
            }
        }
    }

    override fun onStart() {
        super.onStart()
        model.start()
    }

    private var resumed = false

    override fun onResume() {
        super.onResume()
        resumed = true
        model.focusWindow(hasWindowFocus())
    }

    override fun onWindowFocusChanged(hasFocus: Boolean) {
        super.onWindowFocusChanged(hasFocus)
        model.focusWindow(resumed && hasFocus)
    }

    override fun onPause() {
        resumed = false
        model.pause()
        super.onPause()
    }

    override fun onStop() {
        if (!isChangingConfigurations) model.stop()
        super.onStop()
    }
}

internal sealed interface Page {
    data class Chat(val id: String) : Page
    class Search(scope: String?) : Page { var query by mutableStateOf(Query(scope)) }
    data class Details(val peer: String) : Page
    data class Members(val room: String) : Page
    data class Choose(val peer: String? = null) : Page
    class Compose(val id: String?, initial: String? = null) : Page {
        var name by mutableStateOf("")
        var icon by mutableStateOf("home")
        var selection by mutableStateOf(setOfNotNull(initial))
    }
    class Pair : Page {
        val receipt = MatchReceipt()
        var started by mutableStateOf(false)
    }
    data object Checks : Page
}

internal class Navigation {
    var picking: Document? = null
    var selectedFile by mutableStateOf<Selection?>(null)
    var tab by mutableStateOf(Tab.Messages)
    val drafts = mutableStateMapOf<String, String>()
    private val stack = mutableStateListOf<Page>()
    val page get() = stack.lastOrNull()
    fun open(page: Page) { stack.add(page) }
    fun back() { if (stack.isNotEmpty()) stack.removeAt(stack.lastIndex) }
    fun chat(id: String) {
        stack.clear()
        tab = Tab.Messages
        open(Page.Chat(id))
    }

    // Retire only state owned by a deleted or newly read-only chat. A
    // temporary error while reading the directory must not erase drafts.
    fun reconcile(library: Library) {
        val active = library.rooms.filter { it.writable }.mapTo(hashSetOf()) { it.draftKey }
        drafts.keys.toList().filterNot { it in active }.forEach { drafts.remove(it) }
        if (picking?.valid(library) == false) picking = null
        if (selectedFile?.document?.valid(library) == false) selectedFile = null
        stack.removeAll { item ->
            when (item) {
                is Page.Chat -> library.room(item.id) == null
                is Page.Members -> library.room(item.room) == null
                is Page.Search -> item.query.scope?.let { library.room(it) == null } == true
                is Page.Compose -> item.id != null && library.room(item.id)?.writable != true
                else -> false
            }
        }
    }
}

@Composable
private fun KiteHop(model: SampleModel) {
    val screen = model.screen
    val library = screen.library
    val nav = model.nav
    val page = nav.page
    val query = when (page) {
        is Page.Chat -> Query(page.id)
        is Page.Search -> page.query
        else -> null
    }
    val now = screen.snapshot
    val leave = {
        if (!screen.busy) {
            if (now?.pairing == true) model.cancel() else nav.back()
        }
    }
    BackHandler(enabled = page != null, onBack = leave)
    LaunchedEffect(query, now?.id) {
        if (now == null) return@LaunchedEffect
        if (query?.term?.isNotEmpty() == true) delay(220)
        model.watch(query)
    }
    val documents = manageDocuments(model)
    Box(Modifier.fillMaxSize().safeDrawingPadding().imePadding(), contentAlignment = Alignment.TopCenter) {
        Column(Modifier.widthIn(max = 660.dp).fillMaxSize().padding(horizontal = 18.dp)) {
            if (model.transferring) LinearProgressIndicator(Modifier.fillMaxWidth())
            screen.error?.let { Text(stringResource(it), color = palette.error, modifier = Modifier.padding(8.dp)) }
            if (now == null) {
                if (screen.error == null) Hint(stringResource(R.string.opening))
                else Primary(R.string.retry, !screen.busy, model::retry)
                return@Column
            }
            if (page is Page.Pair) {
                PairDevice(model, page, now, leave)
                return@Column
            }
            if (library == null) {
                Hint(stringResource(if (screen.readFailed) R.string.history_error else R.string.opening))
                if (screen.readFailed) Primary(R.string.retry, !screen.busy, model::retry)
                return@Column
            }
            when (page) {
                null -> {
                    if (now.pending) Primary(R.string.check_pending) { nav.open(Page.Pair()) }
                    Box(Modifier.weight(1f)) {
                        Column(Modifier.fillMaxWidth()) {
                            when (nav.tab) {
                                Tab.Messages -> Rooms(library, nav)
                                Tab.Devices -> Devices(library, model)
                                Tab.Settings -> Settings(library, model)
                            }
                        }
                    }
                    Tabs(nav.tab) { nav.tab = it }
                }
                is Page.Chat -> Conversation(page.id, model, library, documents)
                is Page.Search -> Search(page, model, library, documents)
                is Page.Details -> DeviceDetails(page.peer, library, model)
                is Page.Members -> Members(page.room, library, model)
                is Page.Choose -> Choose(library, nav, page.peer)
                is Page.Compose -> ComposeRoom(page, model, library)
                Page.Checks -> Checks(model, now)
                is Page.Pair -> Unit
            }
        }
        model.notice?.let { current ->
            val room = library?.room(current.room)
            if (room != null && room.writable && room.latest?.id == current.id && page !is Page.Pair &&
                (page as? Page.Chat)?.id != room.id) {
                NoticeBanner(current, room, model)
            }
            LaunchedEffect(current) {
                delay(3500)
                if (model.notice == current) model.dismissNotice()
            }
        }
    }
}

@Composable
private fun NoticeBanner(notice: Notice, room: Room, model: SampleModel) {
    val title = if (notice.source == null) stringResource(R.string.new_message)
        else listOf(room.title(), notice.source).filter { it.isNotBlank() }.joinToString(" · ")
    Surface(Modifier.padding(12.dp).widthIn(max = 620.dp), shape = MaterialTheme.shapes.large,
        color = palette.surfaceContainerHigh, shadowElevation = 8.dp) {
        Entry(title, notice.text.orEmpty(), onClick = {
            model.dismissNotice()
            model.nav.chat(room.id)
        }, leading = { Mark(Glyph.Bell, tint = palette.primary) },
            end = { Action(Glyph.Close, R.string.dismiss, onClick = model::dismissNotice) })
    }
}
