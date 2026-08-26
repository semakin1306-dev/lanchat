using System.Windows;
using System.Windows.Media;
using LanChat.Desktop.Core;
using Microsoft.Win32;

namespace LanChat.Desktop;

/// <summary>
/// Клиент — это ОКНО, и ничего кроме окна.
///
/// Значка в трее здесь нет намеренно. Он есть у ядра, где стоит ноль
/// памяти, а в клиенте требовал подключения WinForms — второго
/// UI-фреймворка в процессе. Закрыли окно — процесс завершился, и в
/// покое программа стоит столько, сколько стоит ядро.
///
/// Обмен буфером при этом не прекращается: его делает ядро, окно к нему
/// только подключается.
/// </summary>
public partial class App : Application
{
    private DaemonClient _client = null!;
    private ChatViewModel _vm = null!;
    private MainWindow _window = null!;
    private readonly CancellationTokenSource _life = new();

    protected override async void OnStartup(StartupEventArgs e)
    {
        base.OnStartup(e);

        ApplyTheme();
        _client = new DaemonClient();
        _vm = new ChatViewModel(_client);
        _window = new MainWindow(_client, _vm);
        _window.Show();

        var problem = await DaemonProcess.EnsureRunningAsync(_client, _life.Token);
        if (problem is not null)
        {
            MessageBox.Show(problem, "LanChat — ядро не запустилось",
                MessageBoxButton.OK, MessageBoxImage.Warning);
            return;
        }

        await ReloadAsync();
        _ = ListenLoopAsync();
    }

    // ---------- состояние ----------

    private async Task ReloadAsync()
    {
        try
        {
            var s = await _client.GetStateAsync();
            _vm.SetState(s.State);
            _vm.Reset(s.History);
        }
        catch (Exception ex)
        {
            _window.Status($"не удалось прочитать состояние: {ex.Message}");
        }
    }

    /// <summary>
    /// Держит поток событий. Обрыв — штатное состояние: ядро могли
    /// перезапустить. После переподключения состояние перечитывается
    /// целиком, потому что пропущенные события не повторяются.
    /// </summary>
    private async Task ListenLoopAsync()
    {
        var wasBroken = false;
        while (!_life.IsCancellationRequested)
        {
            try
            {
                if (wasBroken)
                {
                    await ReloadAsync();
                    wasBroken = false;
                }
                await _client.ListenAsync(OnEvent, _life.Token);
            }
            catch (OperationCanceledException) { return; }
            catch { /* ядро недоступно — попробуем снова */ }

            wasBroken = true;
            try { await Task.Delay(1500, _life.Token); }
            catch (OperationCanceledException) { return; }
        }
    }

    private void OnEvent(Event ev)
    {
        Dispatcher.Invoke(() =>
        {
            switch (ev.Type)
            {
                case "msg" when ev.Msg is not null:
                    _vm.Apply(ev.Msg);
                    break;
                case "peers" when ev.Peers is not null:
                    _vm.SetPeers(ev.Peers);
                    break;
                case "state":
                    if (ev.State is not null) _vm.SetState(ev.State);
                    else _ = ReloadAsync();
                    break;
            }
        });
    }

    // ---------- тема ----------

    /// <summary>
    /// Подхватывает тёмную тему Windows. WPF сам этого не делает: без
    /// подмены кистей приложение осталось бы белым в тёмной системе.
    /// </summary>
    private void ApplyTheme()
    {
        var light = true;
        try
        {
            using var k = Registry.CurrentUser.OpenSubKey(
                @"Software\Microsoft\Windows\CurrentVersion\Themes\Personalize");
            if (k?.GetValue("AppsUseLightTheme") is int v) light = v != 0;
        }
        catch { /* нет ключа — считаем светлой */ }

        if (light) return;

        void Set(string key, string hex) => Resources[key] = new SolidColorBrush(
            (Color)ColorConverter.ConvertFromString(hex));

        Set("BgBrush", "#0F1115");
        Set("PanelBrush", "#171A20");
        Set("Panel2Brush", "#1F232B");
        Set("TextBrush", "#E8EAED");
        Set("MutedBrush", "#9AA3AF");
        Set("LineBrush", "#272C35");
        Set("AccentBrush", "#FF3B2F");
        Set("MineBrush", "#C8351F");
        Set("OkBrush", "#34D399");
    }

    protected override void OnExit(ExitEventArgs e)
    {
        _life.Cancel();
        base.OnExit(e);
    }
}
