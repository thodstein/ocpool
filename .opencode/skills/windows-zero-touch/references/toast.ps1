# OCPool Toast — реализация уведомления по умолчанию для Windows 10/11.
#
# Скрипт НЕ принимает параметров командной строки: заголовок и текст передаются
# через переменные окружения OCPOOL_TOAST_TITLE / OCPOOL_TOAST_MESSAGE / OCPOOL_TOAST_TAG.
# Go-код вшивает этот файл через embed.FS, кодирует его в UTF-16LE base64 и
# запускает: powershell.exe -NoProfile -NonInteractive -WindowStyle Hidden
#                          -EncodedCommand <base64>
# а содержимое передаёт в env дочернего процесса. Так секреты/текст не попадают
# в командную строку и не требуют экранного экранирования.
#
# Антиспам и решение "показывать/не показывать" находятся в Go (internal/tray),
# этот скрипт только отображает один Toast и никогда не блокирует приложение.

$ErrorActionPreference = 'Stop'

$title   = $env:OCPOOL_TOAST_TITLE
$message = $env:OCPOOL_TOAST_MESSAGE
$tag     = $env:OCPOOL_TOAST_TAG
if ([string]::IsNullOrWhiteSpace($title))   { $title = 'OCPool' }
if ([string]::IsNullOrWhiteSpace($message)) { $message = '' }
if ([string]::IsNullOrWhiteSpace($tag))     { $tag = 'ocpool-notification' }

try {
    [Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
    [Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom, ContentType = WindowsRuntime] | Out-Null

    # SecurityElement.Escape защищает от XML-инъекции в тексте уведомления.
    $safeTitle   = [System.Security.SecurityElement]::Escape($title)
    $safeMessage = [System.Security.SecurityElement]::Escape($message)

    $toastXml = @"
<toast scenario="default">
  <visual>
    <binding template="ToastGeneric">
      <text>$safeTitle</text>
      <text>$safeMessage</text>
    </binding>
  </visual>
</toast>
"@

    $xml = New-Object Windows.Data.Xml.Dom.XmlDocument
    $xml.LoadXml($toastXml)

    $toast = New-Object Windows.UI.Notifications.ToastNotification $xml
    # Tag/Group позволяют Windows заменять однотипные уведомления, а не копить их.
    $toast.Tag = $tag
    $toast.Group = 'OCPool'

    # Произвольный AppId: уведомление покажется с иконкой PowerShell/приложения;
    # после появления собственного AUMID его можно заменить на 'OCPool.Desktop'.
    [Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('OCPool').Show($toast)
    exit 0
}
catch {
    # Toast недоступен (Windows Server, отключённые уведомления, редакция N).
    # Не показываем модальных окон из фонового процесса; просто фиксируем код,
    # который Go может записать в debug-лог. Для пользователя это не фатально.
    [Console]::Error.WriteLine("OCPool toast failed: $($_.Exception.Message)")
    exit 0
}
