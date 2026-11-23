package server

func canManage(role string) bool                { return role == "admin" || role == "manager" }
func canOperate(role string) bool               { return canManage(role) || role == "operator" }
func canAddService(role string) bool            { return canOperate(role) || role == "developer" }
func canManageProxy(role string) bool           { return canManage(role) || role == "developer" }
func canRebootMachine(role string) bool         { return canManage(role) }
func canManageAccounts(role string) bool        { return canManage(role) }
func canManageFilesAndBackups(role string) bool { return canOperate(role) || role == "developer" }
func canAddMachine(role string) bool            { return canOperate(role) || role == "developer" }
