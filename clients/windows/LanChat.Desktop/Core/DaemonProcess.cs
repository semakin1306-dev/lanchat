using System.Diagnostics;
using System.IO;

namespace LanChat.Desktop.Core;

/// <summary>
/// Следит за тем, чтобы ядро работало.
///
/// Ядро запускается с ключом -daemon: без трея и без открытия окна.
/// Интерфейсом владеет это приложение, и два трея, спорящих за одно
/// состояние, были бы хуже отсутствия одного из них.
///
/// Закрытие окна ядро НЕ останавливает: обмен буфером работает в фоне,
/// в этом весь смысл программы. Останавливает только явный выход.
/// </summary>
public static class DaemonProcess
{
    public const string ExeName = "lanchat.exe";

    /// <summary>
    /// Где искать ядро — по убыванию вероятности.
    ///
    /// ⚠️ Рядом с клиентом ядро искать НЕЛЬЗЯ. Клиент называется
    /// LanChat.exe, ядро — lanchat.exe, а Windows не различает регистр:
    /// это один и тот же путь. Попытка положить их в одну папку не просто
    /// сбивает поиск — она затирает один файл другим. Ядро живёт в
    /// подпапке core\ либо в %LOCALAPPDATA%\LanChat.
    /// </summary>
    public static IEnumerable<string> Candidates()
    {
        var here = AppContext.BaseDirectory;
        yield return Path.Combine(here, "core", ExeName);

        var local = Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData);
        yield return Path.Combine(local, "LanChat", ExeName);

        // Папка сборки — на машине разработчика ядро лежит здесь.
        yield return Path.Combine(here, "..", "..", "..", "..", "..", "..", "dist", ExeName);
    }

    public static string? Find()
    {
        var self = Environment.ProcessPath;
        foreach (var p in Candidates())
        {
            try
            {
                var full = Path.GetFullPath(p);
                if (!File.Exists(full)) continue;

                // Страховка от того же совпадения имён: запустить самого себя
                // с ключом -daemon значит получить второй клиент вместо ядра.
                if (self is not null && string.Equals(full, self, StringComparison.OrdinalIgnoreCase))
                    continue;

                return full;
            }
            catch (ArgumentException) { /* испорченный путь — пропускаем */ }
        }
        return null;
    }

    /// <summary>
    /// Убеждается, что ядро отвечает: пингует, при молчании запускает и ждёт.
    /// Возвращает пояснение неудачи или null при успехе.
    /// </summary>
    public static async Task<string?> EnsureRunningAsync(DaemonClient client, CancellationToken ct = default)
    {
        if (await client.PingAsync(ct)) return null;

        var exe = Find();
        if (exe is null)
        {
            return $"не найдено ядро {ExeName}. Положите его рядом с этой программой " +
                   $"или в {Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData)}\\LanChat";
        }

        try
        {
            // -background, а не -daemon: ядро поднимает свой значок в трее
            // (клиент его не имеет — это только окно), но окно чата при
            // старте не открывает, мы и так его показываем.
            Process.Start(new ProcessStartInfo
            {
                FileName = exe,
                Arguments = "-background",
                UseShellExecute = false,
                CreateNoWindow = true,
            });
        }
        catch (Exception ex)
        {
            return $"не удалось запустить ядро: {ex.Message}";
        }

        // Ядро поднимается меньше секунды, но на холодном диске бывает дольше.
        for (var i = 0; i < 40 && !ct.IsCancellationRequested; i++)
        {
            if (await client.PingAsync(ct)) return null;
            await Task.Delay(250, ct);
        }
        return "ядро запущено, но не отвечает — смотрите " +
               Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ApplicationData), "lanchat", "lanchat.log");
    }
}
