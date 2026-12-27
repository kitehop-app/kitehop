package app.kitehop.sample

import android.os.Bundle
import android.view.WindowManager
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.dp
import androidx.lifecycle.ViewModelProvider

class MainActivity : ComponentActivity() {
    private val model by lazy { ViewModelProvider(this)[SampleModel::class.java] }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        setContent {
            // Protect the comparison digits, but allow capture of the test
            // results after the one-use prompt has gone away.
            val comparing = !model.screen.snapshot?.code.isNullOrEmpty()
            DisposableEffect(comparing) {
                if (comparing) window.addFlags(WindowManager.LayoutParams.FLAG_SECURE)
                onDispose { if (comparing) window.clearFlags(WindowManager.LayoutParams.FLAG_SECURE) }
            }
            val colors = if (isSystemInDarkTheme()) {
                darkColorScheme(primary = Color(0xffabc7ff), onPrimary = Color(0xff072f66))
            } else {
                lightColorScheme(primary = Color(0xff275da7))
            }
            MaterialTheme(colorScheme = colors) {
                Surface(Modifier.fillMaxSize()) { Sample(model) }
            }
        }
    }

    override fun onStart() {
        super.onStart()
        model.start()
    }

    override fun onStop() {
        if (!isChangingConfigurations) model.stop()
        super.onStop()
    }
}

@Composable
private fun Sample(model: SampleModel) {
    val screen = model.screen
    val now = screen.snapshot
    Column(
        modifier = Modifier.fillMaxSize().safeDrawingPadding().imePadding()
            .verticalScroll(rememberScrollState()).padding(20.dp),
        verticalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        Text("KiteHop", style = MaterialTheme.typography.headlineLarge)
        Text(stringResource(R.string.checks), style = MaterialTheme.typography.titleMedium)
        screen.error?.let { Text(stringResource(it), color = MaterialTheme.colorScheme.error) }
        if (now == null) {
            if (screen.error == null) {
                Text(stringResource(R.string.opening))
            } else {
                Button(onClick = model::retry) { Text(stringResource(R.string.retry)) }
            }
            return@Column
        }
        Panel {
            Text(stringResource(R.string.sqlite_ok), color = MaterialTheme.colorScheme.primary)
            Text(
                when {
                    now.online > 0 -> stringResource(R.string.secure, now.online)
                    screen.connected -> stringResource(R.string.offline)
                    else -> stringResource(R.string.wait_secure)
                }
            )
            Text(stringResource(R.string.identity, now.port), style = MaterialTheme.typography.labelLarge)
            Identifier(now.id)
        }
        if (screen.discoveryFailed) Text(stringResource(R.string.no_discovery))
        if (!now.grouped) {
            Panel {
                Text(stringResource(R.string.pair), style = MaterialTheme.typography.titleLarge)
                when {
                    now.pairing -> Pairing(now, screen.busy, model)
                    now.pending -> {
                        now.queryFailure?.let { failure ->
                            val hint = when (failure) {
                                QueryFailure.CANCELED -> R.string.query_canceled
                                QueryFailure.TIMEOUT -> R.string.query_timeout
                                QueryFailure.STORAGE -> R.string.error_storage
                                QueryFailure.UNAVAILABLE -> R.string.query_unavailable
                            }
                            Text(stringResource(hint), color = MaterialTheme.colorScheme.error)
                        }
                        Text(stringResource(R.string.pending))
                        Button(onClick = { model.join("") }, enabled = !screen.busy) {
                            Text(stringResource(R.string.check_pending))
                        }
                    }
                    else -> {
                        if (now.step == "failed") {
                            Text(stringResource(pairFailure(now.error)), color = MaterialTheme.colorScheme.error)
                        }
                        Text(stringResource(R.string.add_first))
                        Addresses(screen, R.string.join, model::join)
                    }
                }
            }
        } else {
            if (now.online == 0) {
                Panel {
                    Text(stringResource(R.string.reconnect))
                    Addresses(screen, R.string.connect, model::connect)
                }
            }
            Panel {
                Text(stringResource(R.string.receive), style = MaterialTheme.typography.titleLarge)
                val message = screen.incoming
                if (message == null) {
                    Text(stringResource(R.string.receive_hint))
                } else {
                    Text(stringResource(R.string.compare))
                    Evidence(message)
                    if (screen.checked == message) {
                        Text(stringResource(R.string.verified), color = MaterialTheme.colorScheme.primary)
                    } else {
                        Button(onClick = { model.verify(message) }, enabled = !screen.busy) {
                            Text(stringResource(R.string.reopen))
                        }
                    }
                }
            }
            Panel {
                Text(stringResource(R.string.send_back), style = MaterialTheme.typography.titleLarge)
                var text by remember { mutableStateOf("") }
                OutlinedTextField(
                    value = text, onValueChange = { if (it.toByteArray().size <= 1024) text = it },
                    label = { Text(stringResource(R.string.test_message)) }, modifier = Modifier.fillMaxWidth(),
                )
                Button(onClick = { model.send(text) }, enabled = !screen.busy && now.online > 0 && text.isNotBlank()) {
                    Text(stringResource(R.string.send))
                }
                screen.sent?.let {
                    Text(stringResource(R.string.sent_hint))
                    Evidence(it)
                }
            }
        }
    }
}

@Composable
private fun Panel(content: @Composable ColumnScope.() -> Unit) {
    Card(Modifier.fillMaxWidth()) {
        Column(
            modifier = Modifier.fillMaxWidth().padding(18.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
            content = content,
        )
    }
}

@Composable
private fun Addresses(screen: Screen, action: Int, choose: (String) -> Unit) {
    var address by remember { mutableStateOf("") }
    screen.addresses.take(8).forEach { candidate ->
        TextButton(onClick = { address = candidate }) { Text(candidate) }
    }
    OutlinedTextField(
        value = address, onValueChange = { if (it.length <= 512) address = it },
        singleLine = true, label = { Text(stringResource(R.string.address)) },
        modifier = Modifier.fillMaxWidth(),
    )
    Button(onClick = { choose(address) }, enabled = !screen.busy && address.isNotBlank()) {
        Text(stringResource(action))
    }
}

@Composable
private fun Pairing(now: Snapshot, busy: Boolean, model: SampleModel) {
    if (now.code.isNotEmpty()) {
        Text(stringResource(R.string.enter_digits))
        Text(now.code, style = MaterialTheme.typography.displayMedium, fontFamily = FontFamily.Monospace)
    } else {
        Text(stringResource(R.string.connecting))
    }
    if (now.step == "confirm") {
        Text(stringResource(R.string.compare_digits))
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            OutlinedButton(onClick = { model.answer(now.token, false) }, enabled = !busy) {
                Text(stringResource(R.string.reject))
            }
            Button(onClick = { model.answer(now.token, true) }, enabled = !busy) {
                Text(stringResource(R.string.approve))
            }
        }
    } else {
        TextButton(onClick = model::cancel, enabled = !busy) { Text(stringResource(R.string.cancel)) }
    }
}

@Composable
private fun Evidence(message: Message) {
    SelectionContainer { Text(message.text, style = MaterialTheme.typography.bodyLarge) }
    Text(stringResource(R.string.message_id), style = MaterialTheme.typography.labelLarge)
    Identifier(message.id)
}

@Composable
private fun Identifier(value: String) {
    SelectionContainer {
        Text(value, style = MaterialTheme.typography.bodySmall, fontFamily = FontFamily.Monospace)
    }
}

private fun pairFailure(error: String): Int = when (error) {
    "canceled" -> R.string.canceled
    "timeout" -> R.string.timeout
    "not_committed" -> R.string.not_committed
    "storage" -> R.string.error_storage
    else -> R.string.unavailable
}
