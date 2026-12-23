package service

func openAIStickyAccountMatchesGroup(account *Account, groupID *int64) bool {
	if account == nil { return false }
	if groupID == nil { return len(account.AccountGroups) == 0 && len(account.GroupIDs) == 0 }
	for _, id := range account.GroupIDs { if id == *groupID { return true } }
	for _, membership := range account.AccountGroups { if membership.GroupID == *groupID { return true } }
	return false
}
