include $(TOPDIR)/rules.mk

PKG_NAME:=luci-app-rule-bot-client
PKG_VERSION:=$(if $(RULE_BOT_CLIENT_VERSION),$(RULE_BOT_CLIENT_VERSION),0.1.0)
PKG_RELEASE:=1
PKG_LICENSE:=AGPL-3.0-only
PKG_MAINTAINER:=Aethersailor
PKG_BUILD_DEPENDS:=luci-base/host

# Some themes key their browser cache only on the LuCI release. Keep menu
# URLs stable and give the application modules their own package revision.
RBC_MODULE:=rule_bot_client_v$(subst -,_,$(subst .,_,$(PKG_VERSION)))_$(PKG_RELEASE)
RBC_RES:=/www/luci-static/resources

include $(INCLUDE_DIR)/package.mk

define Package/luci-app-rule-bot-client
  PKGARCH:=$(if $(RULE_BOT_CLIENT_PACKAGE_ARCH),$(RULE_BOT_CLIENT_PACKAGE_ARCH),$(ARCH))
  SECTION:=net
  CATEGORY:=Network
  SUBMENU:=Web Servers/Proxies
  TITLE:=Multi-controller Mihomo MATCH collector with LuCI
  URL:=https://github.com/Aethersailor/Rule-Bot-Client
  DEPENDS:=+ca-bundle +rpcd +rpcd-mod-ucode +ucode +ucode-mod-fs +luci-base
endef

ifneq ($(RULE_BOT_CLIENT_PACKAGE_ARCH),)
# Batch releases install prebuilt, already-stripped static Go executables.
# Keep their build metadata and never run a foreign target strip tool on them.
RSTRIP:=:
endif

define Package/luci-app-rule-bot-client/description
 Rule-Bot Client collects final MATCH domains from multiple Mihomo controllers.
 This architecture-specific package contains the collector, procd service,
 OpenClash/Nikki/manual-controller adapter, and LuCI management interface.
endef

define Build/Prepare
	mkdir -p $(PKG_BUILD_DIR)
	cp $(CURDIR)/src/rule-bot-client-openwrt $(PKG_BUILD_DIR)/rule-bot-client-openwrt
endef

define Build/Compile
endef

define Package/luci-app-rule-bot-client/conffiles
/etc/config/rule_bot_client
/etc/rule-bot-client/credentials/
/etc/rule-bot-client/certs/
/etc/rule-bot-client/exclude.list
/etc/rule-bot-client/data/
/etc/rule-bot-client/recover.sh
endef

define Package/luci-app-rule-bot-client/install
	$(INSTALL_DIR) $(1)/usr/bin $(1)/usr/libexec $(1)/etc/init.d $(1)/etc/config
	$(INSTALL_BIN) $(PKG_BUILD_DIR)/rule-bot-client-openwrt $(1)/usr/libexec/rule-bot-client-openwrt
	$(LN) ../libexec/rule-bot-client-openwrt $(1)/usr/bin/rule-bot-client
	$(INSTALL_BIN) ./files/etc/init.d/rule-bot-client $(1)/etc/init.d/rule-bot-client
	$(INSTALL_CONF) ./files/etc/config/rule_bot_client $(1)/etc/config/rule_bot_client

	$(INSTALL_DIR) $(1)/etc/rule-bot-client/credentials $(1)/etc/rule-bot-client/certs $(1)/etc/rule-bot-client/data
	$(INSTALL_CONF) ./files/etc/rule-bot-client/exclude.list $(1)/etc/rule-bot-client/exclude.list
	$(INSTALL_BIN) ./files/etc/rule-bot-client/recover.sh $(1)/etc/rule-bot-client/recover.sh

	$(INSTALL_DIR) $(1)/lib/upgrade/keep.d
	$(INSTALL_CONF) ./files/lib/upgrade/keep.d/rule-bot-client $(1)/lib/upgrade/keep.d/rule-bot-client

	$(INSTALL_DIR) $(1)/usr/share/rpcd/ucode $(1)/usr/share/rpcd/acl.d $(1)/usr/share/luci/menu.d
	$(INSTALL_BIN) ./files/usr/share/rpcd/ucode/luci.rule_bot_client $(1)/usr/share/rpcd/ucode/luci.rule_bot_client
	$(INSTALL_CONF) ./files/usr/share/rpcd/acl.d/luci-app-rule-bot-client.json $(1)/usr/share/rpcd/acl.d/luci-app-rule-bot-client.json
	$(INSTALL_CONF) ./files/usr/share/luci/menu.d/luci-app-rule-bot-client.json $(1)/usr/share/luci/menu.d/luci-app-rule-bot-client.json
	$(INSTALL_DIR) $(1)/usr/lib/lua/luci/i18n
	$(STAGING_DIR_HOSTPKG)/bin/po2lmo ./po/zh_Hans/rule_bot_client.po $(1)/usr/lib/lua/luci/i18n/rule_bot_client.zh-cn.lmo

	$(INSTALL_DIR) $(1)$(RBC_RES)/$(RBC_MODULE) $(1)$(RBC_RES)/view/$(RBC_MODULE)
	$(INSTALL_DATA) ./files$(RBC_RES)/rule_bot_client/* $(1)$(RBC_RES)/$(RBC_MODULE)/
	$(INSTALL_DATA) ./files$(RBC_RES)/view/rule_bot_client/*.js $(1)$(RBC_RES)/view/$(RBC_MODULE)/
	$(SED) 's|"rule_bot_client/|"$(RBC_MODULE)/|g' $(1)/usr/share/luci/menu.d/luci-app-rule-bot-client.json
	$(SED) 's|require rule_bot_client\.|require $(RBC_MODULE).|g' -e 's|rule_bot_client/style.css|$(RBC_MODULE)/style.css|g' \
		$(1)$(RBC_RES)/$(RBC_MODULE)/widgets.js $(1)$(RBC_RES)/view/$(RBC_MODULE)/*.js
endef

define Package/luci-app-rule-bot-client/postinst
#!/bin/sh
[ -n "$${IPKG_INSTROOT}" ] && exit 0
/bin/mkdir -p /etc/crontabs
/bin/touch /etc/crontabs/root
cron_line='17 4 * * * /usr/libexec/rule-bot-client-openwrt update_auto >/dev/null 2>&1'
if ! /bin/grep -Fqx "$${cron_line}" /etc/crontabs/root; then
	/usr/bin/printf '%s\n' "$${cron_line}" >> /etc/crontabs/root || exit 1
	/etc/init.d/cron restart >/dev/null 2>&1 || true
fi
initialize_output=$$(/usr/libexec/rule-bot-client-openwrt initialize 2>&1)
initialize_status=$$?
if [ "$${initialize_status}" -ne 0 ]; then
	/usr/bin/printf '%s\n' \
		'Rule-Bot Client configuration initialization failed; the package was installed with its service stopped:' \
		"$${initialize_output}" >&2
fi
/etc/init.d/rule-bot-client enable >/dev/null 2>&1 || true
if [ "$${initialize_status}" -eq 0 ]; then
	/etc/init.d/rule-bot-client restart >/dev/null 2>&1 || true
else
	/etc/init.d/rule-bot-client stop >/dev/null 2>&1 || true
fi
(
	/bin/sleep 1
	/etc/init.d/rpcd reload >/dev/null 2>&1 || true
	/etc/init.d/uhttpd reload >/dev/null 2>&1 || true
) >/dev/null 2>&1 &
exit 0
endef

define Package/luci-app-rule-bot-client/prerm
#!/bin/sh
[ -n "$${IPKG_INSTROOT}" ] && exit 0
cron_line='17 4 * * * /usr/libexec/rule-bot-client-openwrt update_auto >/dev/null 2>&1'
if [ -f /etc/crontabs/root ] && /bin/grep -Fqx "$${cron_line}" /etc/crontabs/root; then
	temporary=$$(mktemp /etc/crontabs/.rule-bot-client.XXXXXX) || exit 1
	trap '/bin/rm -f "$${temporary}"' EXIT
	/bin/grep -Fvx "$${cron_line}" /etc/crontabs/root > "$${temporary}" || [ "$$?" -eq 1 ] || exit 1
	/bin/mv -f "$${temporary}" /etc/crontabs/root || exit 1
	trap - EXIT
	/etc/init.d/cron restart >/dev/null 2>&1 || true
fi
/etc/init.d/rule-bot-client stop >/dev/null 2>&1 || true
/etc/init.d/rule-bot-client disable >/dev/null 2>&1 || true
exit 0
endef

define Package/luci-app-rule-bot-client/postrm
#!/bin/sh
[ -n "$${IPKG_INSTROOT}" ] && exit 0
(
	/bin/sleep 1
	/etc/init.d/rpcd reload >/dev/null 2>&1 || true
	/etc/init.d/uhttpd reload >/dev/null 2>&1 || true
) >/dev/null 2>&1 &
exit 0
endef

$(eval $(call BuildPackage,luci-app-rule-bot-client))
