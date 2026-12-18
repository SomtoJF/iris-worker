package model

type CompanyAlias struct {
	IdCompanyAlias uint    `gorm:"primaryKey;autoIncrement;column:id_company_alias"`
	CompanyID      uint    `gorm:"column:id_company;not null;uniqueIndex:idx_company_alias_unique,priority:1"`
	Company        Company `gorm:"foreignKey:CompanyID;references:IdCompany;constraint:OnDelete:CASCADE"`
	Alias          string  `gorm:"column:alias;type:text;not null;uniqueIndex:idx_company_alias_unique,priority:2;index:idx_company_alias_lookup;check:chk_company_alias_normalized,alias <> '' AND alias = lower(btrim(alias))"`
}

func (CompanyAlias) TableName() string {
	return "company_alias"
}
