package main

// fork_config.go 集中收口 fork 扩展的配置默认值、环境变量与托管字段列表，
// 让 cmd/server/config.go 只需极少的单行接入点，降低后续合并上游的冲突面。

func applyForkDefaults(c *Config) {
	applyRestrictionDefaults(c)
	c.HostedProbe = defaultHostedProbe()
	c.SessionSticky.AssignStrategy = "hash"
	c.SessionSticky.ActiveWindow = "5m"
	c.SessionSticky.SoftCapRatio = 0
}

func applyForkEnv(c *Config) {
	applyRestrictionEnv(c)
	applySessionBalanceEnv(c)
}

func (c *Config) forkEnvironmentManagedFields() []string {
	out := c.restrictionEnvironmentManagedFields()
	return append(out, c.sessionBalanceEnvironmentManagedFields()...)
}
