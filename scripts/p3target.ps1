Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing

# P3 靶窗：状态只写在控件里，于是 UIA 读回来的就是地面真值，不需要看图猜。
# 只有内容不会变的控件才设 AccessibleName：WinForms 里 AccessibleName 一旦设置就
# 成为 UIA Name，会盖住 Text 的变化（实测：按钮改名后 Name 仍是旧的 AccessibleName）。
# 计数按钮、两个回显标签靠 Text 暴露自己，脚本才测得出「动作真的进了应用」。
# Name 属性则多数 .NET 版本会当成 AutomationId，比 Name 稳定。

$form = New-Object System.Windows.Forms.Form
$form.Text = "RWM-P3-TARGET"
$form.ClientSize = New-Object System.Drawing.Size(560, 380)
$form.StartPosition = "Manual"
$form.Location = New-Object System.Drawing.Point(1120, 360)
$form.TopMost = $false

$script:clicks = 0
$script:marker = $null

$echo = New-Object System.Windows.Forms.Label
$echo.Name = "actionLabel"
$echo.Text = "最近动作: 无"
$echo.Location = New-Object System.Drawing.Point(20, 250)
$echo.Size = New-Object System.Drawing.Size(520, 24)
$echo.Font = New-Object System.Drawing.Font("Microsoft YaHei UI", 11)

$live = New-Object System.Windows.Forms.Label
$live.Name = "liveLabel"
$live.Text = "输入框当前: 初始文本"
$live.Location = New-Object System.Drawing.Point(20, 280)
$live.Size = New-Object System.Drawing.Size(520, 24)
$live.Font = New-Object System.Drawing.Font("Microsoft YaHei UI", 11)

$btn = New-Object System.Windows.Forms.Button
$btn.Name = "clickButton"
# 不写 AccessibleName：按钮要靠 Text 把自己的状态报出去，脚本才测得出点击真进了应用。
$btn.Text = "计数按钮"
$btn.Location = New-Object System.Drawing.Point(20, 20)
$btn.Size = New-Object System.Drawing.Size(160, 40)
$btn.Font = New-Object System.Drawing.Font("Microsoft YaHei UI", 11)
$btn.Add_Click({
    $script:clicks = $script:clicks + 1
    # 按钮自己改名：click_element 之后 element_info 读到的新名字，就是这一次点击
    # 真的进了窗口过程的证据，而不是 UIA 缓存里的旧值。
    $btn.Text = "计数: " + $script:clicks
    $echo.Text = "最近动作: invoke 第 " + $script:clicks + " 次"
    if ($script:clicks -eq 1) { Start-DelayedMarker }
})

$chk = New-Object System.Windows.Forms.CheckBox
$chk.Name = "agreeCheck"
$chk.Text = "接受条款"
$chk.Location = New-Object System.Drawing.Point(20, 80)
$chk.Size = New-Object System.Drawing.Size(200, 28)
$chk.Font = New-Object System.Drawing.Font("Microsoft YaHei UI", 11)
$chk.Add_CheckedChanged({
    $echo.Text = "最近动作: toggle " + $(if ($chk.Checked) { "on" } else { "off" })
})

$edit = New-Object System.Windows.Forms.TextBox
$edit.Name = "echoBox"
$edit.AccessibleName = "回显输入框"
$edit.Text = "初始文本"
$edit.Location = New-Object System.Drawing.Point(20, 130)
$edit.Size = New-Object System.Drawing.Size(360, 30)
$edit.Font = New-Object System.Drawing.Font("Microsoft YaHei UI", 11)
# set_element_value 是否真打进了 WinForms 控件，看这个标签变没变就知道：
# 它只有 TextChanged 触发时才会更新，而 SetValue 必须走完整的通知链。
$edit.Add_TextChanged({ $live.Text = "输入框当前: " + $edit.Text })

$combo = New-Object System.Windows.Forms.ComboBox
$combo.Name = "pickCombo"
$combo.AccessibleName = "选项下拉"
$combo.DropDownStyle = [System.Windows.Forms.ComboBoxStyle]::DropDownList
$combo.Location = New-Object System.Drawing.Point(20, 180)
$combo.Size = New-Object System.Drawing.Size(200, 30)
$combo.Font = New-Object System.Drawing.Font("Microsoft YaHei UI", 11)
[void]$combo.Items.AddRange(@("选项一", "选项二", "选项三"))
$combo.SelectedIndex = 0
$combo.Add_SelectedIndexChanged({
    $echo.Text = "最近动作: select " + $combo.SelectedItem
})

function Start-DelayedMarker {
    # Tick 的脚本块看不到函数内的局部变量（实测 $timer 在里面是 null），所以放 script 作用域，
    # 和 handler 里能读到的 $form、$script:clicks 一样。
    $script:timer = New-Object System.Windows.Forms.Timer
    $script:timer.Interval = 2500
    $script:timer.Add_Tick({
        $script:timer.Stop()
        $label = New-Object System.Windows.Forms.Label
        $label.Name = "readyMarker"
        $label.Text = "延迟标记 READY-" + $script:clicks
        $label.Location = New-Object System.Drawing.Point(20, 315)
        $label.Size = New-Object System.Drawing.Size(520, 24)
        $label.Font = New-Object System.Drawing.Font("Microsoft YaHei UI", 11)
        $label.ForeColor = [System.Drawing.Color]::ForestGreen
        $form.Controls.Add($label)
        $script:marker = $label
    })
    $script:timer.Start()
}

foreach ($c in @($btn, $chk, $edit, $combo, $echo, $live)) {
    $form.Controls.Add($c)
}

$form.Show()
[System.Windows.Forms.Application]::Run($form)
