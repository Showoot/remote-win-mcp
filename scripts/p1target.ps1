Add-Type -AssemblyName System.Windows.Forms
$form = New-Object System.Windows.Forms.Form
$form.Text = "RWM-P1-TARGET len=0 sel=0"
$form.Size = New-Object System.Drawing.Size(520, 260)
$form.StartPosition = "Manual"
$form.Location = New-Object System.Drawing.Point(1100, 400)
$box = New-Object System.Windows.Forms.TextBox
$box.Multiline = $true
$box.Dock = "Fill"
$box.Font = New-Object System.Drawing.Font("Microsoft YaHei UI", 14)
# WinForms TextBox has no Ctrl+A of its own, so implement it here.
$box.Add_KeyDown({
    $want = [System.Windows.Forms.Keys]::Control -bor [System.Windows.Forms.Keys]::A
    if ($_.KeyData -eq $want) {
        $box.SelectAll()
        $_.Handled = $true
    }
    $form.Text = "RWM-P1-TARGET len=" + $box.TextLength + " sel=" + $box.SelectionLength
})
$box.Add_TextChanged({ $form.Text = "RWM-P1-TARGET len=" + $box.TextLength + " sel=" + $box.SelectionLength })
$form.Controls.Add($box)
$form.Show()
[System.Windows.Forms.Application]::Run($form)
