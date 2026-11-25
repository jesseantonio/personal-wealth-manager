package main

// O calendário dos planos DCA usa o fuso do usuário (REPORT_TIMEZONE), e as
// imagens distroless não têm a base de fusos: ela vai dentro do binário.
import _ "time/tzdata"
