#!/bin/tclsh
# Gibt Ports der CCU Nuki Bridge in der Firewall der Zentrale frei (nur Heimnetz) bzw. nimmt sie wieder heraus.
# Aufruf: firewall.tcl add|remove <Port> ...
source /lib/libfirewall.tcl

set mode [lindex $argv 0]
set ports [lrange $argv 1 end]
set mine /usr/local/addons/nukibridge/firewall.ports
set added {}
catch { set f [open $mine r]; set added [string trim [read $f]]; close $f }

Firewall_setLoggingEnabled 1
Firewall_loadConfiguration
set changed 0
foreach p $ports {
  if {![string is integer -strict $p] || $p < 1 || $p > 65535} { continue }
  set i [lsearch -exact $Firewall_USER_PORTS $p]
  if {$mode == "add" && $i < 0} {
    lappend Firewall_USER_PORTS $p
    if {[lsearch -exact $added $p] < 0} { lappend added $p }
    set changed 1
  } elseif {$mode == "remove" && $i >= 0 && [lsearch -exact $added $p] >= 0} {
    set Firewall_USER_PORTS [lreplace $Firewall_USER_PORTS $i $i]
    set changed 1
  }
}
if {$changed} {
  Firewall_saveConfiguration
  Firewall_configureFirewall
  catch { exec -- logger -t nukibridge -p user.info "Firewall: $mode $ports" }
}
if {$mode == "add"} {
  catch { set f [open $mine w]; puts $f $added; close $f }
}
puts ok
